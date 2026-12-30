package main

// Couche de compatibilité : les routes et les formats de réponse de Cospend 4.3.0, tels que
// l'appli Android MoneyBuster les appelle. Code écrit d'après le comportement observé de
// l'API, sans reprise du code de Cospend.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	levelViewer      = 1
	levelParticipant = 2
	levelMaintainer  = 3
	levelAdmin       = 4

	cospendVersion = "4.3.0" // au-dessus de 1.6.1, MoneyBuster passe par les routes OCS
	ocsBase        = "/ocs/v2.php/apps/cospend/api/v1"
	// Anciennes routes publiques, hors OCS : MoneyBuster les appelle quand il ne lit pas la version de
	// Cospend (VersatileProjectSyncClient.java:100-102), par exemple sans compte configuré derrière un proxy
	// qui refuse /ocs/v2.php/cloud/capabilities. « apiv2 » ne sert que pour la liste des dépenses (:844).
	legacyBase = "/index.php/apps/cospend/api/projects/{token}/{password}"
)

var frequencies = "ndwbsmy"

type server struct {
	st       *Store
	now      func() int64
	ipHeader string
	// ocrDir : dossier du moteur et des modèles de lecture de ticket, servis sous /static/ocr/ ; vide, le site ne propose pas la lecture.
	ocrDir string
	// userHeader : en-tête où le proxy d'authentification écrit l'identifiant ; devUser : compte forcé, pour un poste.
	userHeader, devUser string
	oidc                *oidc    // nil : pas de connexion OpenID Connect pour l'appli
	appCodes            appCodes // codes à usage unique de la connexion de l'appli par le site
	seen                sync.Map // comptes web déjà créés en base
	lastEditMu          sync.Mutex
	lastEdit            map[string]int64 // dernière notification « a modifié » par projet et personne, voir quietEdit
	// ntfyURL : adresse complète du sujet ntfy ; publicURL : adresse d'Ardoise vue du dehors, pour les liens.
	ntfyURL, ntfyToken, publicURL string
	fails                         *limiter
	demo                          bool   // serveur de démonstration ouvert à tous : ni pièce jointe ni import de fichier
	demoMax                       int64  // taille de la base au-delà de laquelle la démonstration refuse d'écrire
	ntfyLang                      string // langue des notifications : elles n'ont pas de lecteur connu, donc pas de langue de page
}

func newServer(st *Store) *server {
	return &server{st: st, now: func() int64 { return time.Now().Unix() }, fails: &limiter{hits: map[string][]int64{}}}
}

// lockBills finit de recevoir la demande, puis prend billMu ; il rend de quoi le lâcher. Dans cet ordre : pour répondre,
// net/http attend la fin d'un corps non lu, et un envoi laissé en suspens bloquerait les dépenses de tout le monde.
func (s *server) lockBills(r *http.Request) (unlock func()) {
	io.Copy(io.Discard, r.Body)
	s.st.billMu.Lock()
	return s.st.billMu.Unlock
}

// limiter bloque une adresse après trop d'échecs d'authentification : ces routes sont
// ouvertes sans SSO, protégées seulement par un mot de passe.
type limiter struct {
	mu   sync.Mutex
	hits map[string][]int64
}

const (
	maxFails   = 10
	failWindow = 600 // secondes
	maxTracked = 10000
)

// limitKey regroupe les adresses d'une même plage : un client IPv6 change d'adresse à volonté dans son /64.
// L'IPv4 mappée en IPv6 compte comme de l'IPv4 ; une chaîne qui n'est pas une adresse sert telle quelle.
func limitKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.WithZone("").Unmap()
	if a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().String()
	}
	return a.String()
}

func (l *limiter) recent(key string, now int64) []int64 {
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now-t < failWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.hits, key)
	} else {
		l.hits[key] = kept
	}
	return kept
}

func (l *limiter) blocked(ip string, now int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(limitKey(ip), now)) >= maxFails
}

func (l *limiter) fail(ip string, now int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := limitKey(ip)
	if _, known := l.hits[key]; !known && len(l.hits) >= maxTracked {
		// Table pleine : purger les expirées, sans jamais vider celles des clients en cours de blocage
		// (la vider d'un coup permettait à un balayage d'adresses d'effacer son propre compteur).
		for k := range l.hits {
			l.recent(k, now)
		}
		if len(l.hits) >= maxTracked {
			// Toujours pleine : la plage qui a le moins d'échecs cède sa place (une plage bloquée ou près de l'être
			// reste), la plus ancienne à égalité. Ignorer la nouvelle venue laissait essayer sans limite quiconque
			// arrivait après le remplissage.
			oldest, at, fewest := "", now+1, maxFails+1
			for k, h := range l.hits {
				if n, last := min(len(h), maxFails), h[len(h)-1]; n < fewest || (n == fewest && last < at) {
					oldest, at, fewest = k, last, n
				}
			}
			delete(l.hits, oldest)
		}
	}
	l.hits[key] = append(l.recent(key, now), now)
}

func (s *server) clientIP(r *http.Request) string {
	if s.ipHeader != "" {
		// Un proxy qui ajoute à X-Forwarded-For met l'adresse qu'il a vue en dernier : le début est écrit par le client.
		v := r.Header.Get(s.ipHeader)
		if v = strings.TrimSpace(v[strings.LastIndex(v, ",")+1:]); v != "" {
			return v
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// params réunit la chaîne de requête, un corps de formulaire et un corps JSON :
// MoneyBuster envoie des formulaires, le web de Cospend du JSON.
type params map[string]string

func readParams(w http.ResponseWriter, r *http.Request) params {
	p := params{}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			for k, v := range body {
				switch x := v.(type) {
				case string:
					p[k] = x
				case float64:
					p[k] = strconv.FormatFloat(x, 'f', -1, 64)
				case bool:
					p[k] = strconv.FormatBool(x)
				}
			}
		}
	}
	if r.ParseForm() == nil {
		for k, v := range r.Form {
			if len(v) > 0 {
				p[k] = v[0]
			}
		}
	}
	return p
}

// str rend la première clé présente : les routes OCS et les anciennes routes nomment
// différemment les mêmes champs (payedFor / payed_for, categoryId / categoryid…).
func (p params) str(keys ...string) *string {
	for _, k := range keys {
		if v, ok := p[k]; ok {
			return &v
		}
	}
	return nil
}

func (p params) int(keys ...string) *int64 {
	if s := p.str(keys...); s != nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(*s), 10, 64); err == nil {
			return &n
		}
	}
	return nil
}

func (p params) float(keys ...string) *float64 {
	if s := p.str(keys...); s != nil {
		// NaN et Inf passent ParseFloat : stockés, ils rendent les soldes et le JSON du projet illisibles.
		if f, err := strconv.ParseFloat(strings.TrimSpace(*s), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f
		}
	}
	return nil
}

func (p params) bool(keys ...string) *bool {
	if s := p.str(keys...); s != nil {
		switch strings.ToLower(*s) {
		case "true", "1":
			v := true
			return &v
		case "false", "0":
			v := false
			return &v
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	// Encoder avant d'écrire : une valeur que JSON refuse donne un 500, pas un 200 au corps vide.
	body, err := json.Marshal(v)
	if err != nil {
		log.Printf("réponse non encodable : %v", err)
		status, body = http.StatusInternalServerError, []byte(`{"ocs":{"meta":{"status":"failure","statuscode":500,"message":"Internal Server Error"},"data":[]}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(append(body, '\n'))
}

// plainWriter marque les réponses des anciennes routes : le contenu seul, sans l'enveloppe OCS
// (ServerResponse.java:67-92 lit le corps brut quand isOcsResponse est faux).
type plainWriter struct{ http.ResponseWriter }

func isPlain(w http.ResponseWriter) bool { _, ok := w.(plainWriter); return ok }

// ocs enveloppe une réponse comme le fait Nextcloud pour /ocs/v2.php.
func ocs(w http.ResponseWriter, status int, data any) {
	if isPlain(w) {
		if text, ok := data.(string); ok { // « OK » doit arriver nu : MoneyBuster le compare tel quel (MoneyBusterServerSyncHelper.java:446)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(status)
			io.WriteString(w, text+"\n")
			return
		}
		writeJSON(w, status, data)
		return
	}
	meta := map[string]any{"status": "ok", "statuscode": status, "message": "OK"}
	if status >= 400 {
		meta["status"], meta["message"] = "failure", http.StatusText(status)
	}
	writeJSON(w, status, map[string]any{"ocs": map[string]any{"meta": meta, "data": data}})
}

func fail(w http.ResponseWriter, status int, key, msg string) {
	ocs(w, status, map[string]string{key: msg})
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("erreur interne : %v", err)
	fail(w, http.StatusInternalServerError, "error", "internal error")
}

type pctx struct {
	uid   string // vide pour un invité
	pid   string
	level int
	actor string // invité : la personne du lien, comme le web (« Nom (invité) »), jamais le jeton
}

// guestFull : un lien d'invité n'ajoute plus rien au-delà de ce qu'un export sait rapporter, pour ne pas remplir le
// disque de la base. Les comptes, eux, n'ont pas de limite.
func (s *server) guestFull(pid string) (bool, error) {
	n, err := s.st.CountBills(pid, BillFilter{})
	return n >= maxGuestBills, err
}

var maxGuestBills = int64(maxImportBills) // variable pour les essais

type phandler func(w http.ResponseWriter, r *http.Request, c pctx, p params)

// basicUser vérifie l'identifiant et le mot de passe d'appli. plain : réponse hors enveloppe OCS.
func (s *server) basicUser(w http.ResponseWriter, r *http.Request, plain bool) (string, bool) {
	deny := func(status int, msg string) (string, bool) {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Ardoise"`)
		}
		if plain {
			writeJSON(w, status, map[string]string{"message": msg})
		} else {
			fail(w, status, "message", msg)
		}
		return "", false
	}
	ip, now := s.clientIP(r), s.now()
	if s.fails.blocked(ip, now) {
		return deny(http.StatusTooManyRequests, "too many failed logins, retry later")
	}
	uid, pw, ok := r.BasicAuth()
	if !ok {
		return deny(http.StatusUnauthorized, "authentication required")
	}
	if !s.st.CheckAppPassword(uid, pw) {
		s.fails.fail(ip, now)
		return deny(http.StatusUnauthorized, "invalid credentials")
	}
	return uid, true
}

func (s *server) user(h func(w http.ResponseWriter, r *http.Request, uid string, p params)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if uid, ok := s.basicUser(w, r, false); ok {
			h(w, r, uid, readParams(w, r))
		}
	}
}

func (s *server) proj(min int, h phandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := s.basicUser(w, r, false)
		if !ok {
			return
		}
		pid := r.PathValue("projectId")
		level, err := s.st.AccessLevel(uid, pid)
		if err != nil {
			serverError(w, err)
			return
		}
		if level < min {
			// Même réponse que le projet existe ou non : ne pas révéler les identifiants de projet.
			fail(w, http.StatusUnauthorized, "message", "insufficient access level")
			return
		}
		h(w, r, pctx{uid: uid, pid: pid, level: level}, readParams(w, r))
	}
}

// pub sert les routes d'invité : un jeton de lien public et, s'il y en a un, son mot de passe.
// plain : ancienne route, réponse sans enveloppe OCS.
func (s *server) pub(min int, plain bool, h phandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if plain {
			w = plainWriter{w}
		}
		ip, now := s.clientIP(r), s.now()
		if s.fails.blocked(ip, now) {
			fail(w, http.StatusTooManyRequests, "message", "too many failed attempts, retry later")
			return
		}
		sh, err := s.st.LinkShare(r.PathValue("token"))
		if err != nil && !errors.Is(err, errNotFound) {
			serverError(w, err)
			return
		}
		wrongPw := err == nil && sh.Passwd != nil && *sh.Passwd != "" &&
			subtle.ConstantTimeCompare([]byte(*sh.Passwd), []byte(r.PathValue("password"))) != 1
		if err != nil || wrongPw {
			s.fails.fail(ip, now)
			fail(w, http.StatusUnauthorized, "message", "project not found or invalid password")
			return
		}
		// Comme sur le web : un lien saisit au plus des dépenses, même importé de Cospend à un niveau supérieur.
		level := sh.AccessLevel
		if level > levelParticipant {
			level = levelParticipant
		}
		if level < min {
			fail(w, http.StatusUnauthorized, "message", "insufficient access level")
			return
		}
		actor, err := s.linkActor(sh)
		if err != nil {
			serverError(w, err)
			return
		}
		h(w, r, pctx{pid: sh.ProjectID, level: level, actor: actor}, readParams(w, r))
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status.php", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"installed": true, "maintenance": false, "needsDbUpgrade": false,
			"version": "35.0.3.1", "versionstring": "35.0.3", "edition": "", "productname": "Ardoise", "extendedSupport": false})
	})
	// Sans authentification : ne révèle que la version annoncée, et MoneyBuster en a besoin pour choisir ses routes.
	mux.HandleFunc("GET /ocs/v2.php/cloud/capabilities", func(w http.ResponseWriter, r *http.Request) {
		ocs(w, 200, map[string]any{
			"version": map[string]any{"major": 35, "minor": 0, "micro": 3, "string": "35.0.3", "edition": "", "extendedSupport": false},
			"capabilities": map[string]any{
				"cospend": map[string]any{"version": cospendVersion, "federation": map[string]any{"enabled": false}},
				"theming": map[string]any{"name": "Ardoise", "color": "#3d5a66", "color-text": "#ffffff", "color-element": "#3d5a66"},
			}})
	})
	mux.HandleFunc("GET /index.php/apps/cospend/api/ping", func(w http.ResponseWriter, r *http.Request) {
		if uid, ok := s.basicUser(w, r, true); ok {
			writeJSON(w, 200, []string{uid})
		}
	})
	mux.HandleFunc("GET "+ocsBase+"/ping", s.user(func(w http.ResponseWriter, r *http.Request, uid string, _ params) {
		ocs(w, 200, []string{uid})
	}))
	mux.HandleFunc("GET "+ocsBase+"/projects", s.user(s.listProjects))
	mux.HandleFunc("POST "+ocsBase+"/projects", s.user(s.createProject))
	reg := func(method, path string, min int, h phandler) {
		mux.HandleFunc(method+" "+ocsBase+"/projects/{projectId}"+path, s.proj(min, h))
		mux.HandleFunc(method+" "+ocsBase+"/public/projects/{token}/{password}"+path, s.pub(min, false, h))
		mux.HandleFunc(method+" "+legacyBase+path, s.pub(min, true, h))
	}
	reg("GET", "", levelViewer, s.getProject)
	reg("PUT", "", levelAdmin, s.editProject)
	reg("DELETE", "", levelAdmin, s.deleteProject)
	reg("GET", "/settlement", levelViewer, s.getSettlement)
	reg("GET", "/members", levelViewer, s.getMembers)
	reg("POST", "/members", levelMaintainer, s.createMember)
	reg("PUT", "/members/{memberId}", levelMaintainer, s.editMember)
	reg("DELETE", "/members/{memberId}", levelMaintainer, s.deleteMember)
	reg("GET", "/bills", levelViewer, s.getBills)
	reg("POST", "/bills", levelParticipant, s.createBill)
	reg("GET", "/bills/{billId}", levelViewer, s.getBill)
	reg("PUT", "/bills/{billId}", levelParticipant, s.editBill)
	reg("DELETE", "/bills/{billId}", levelParticipant, s.deleteBill)
	mux.HandleFunc("GET /index.php/apps/cospend/apiv2/projects/{token}/{password}/bills", s.pub(levelViewer, true, s.getBills))
	s.apiRoutes(mux)
	s.webRoutes(mux)
	return logRequests(s.withNotFound(mux))
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// logRequests journalise la route reconnue, jamais le chemin réel : celui des invités
// contient le jeton et le mot de passe du projet.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = r.Method + " (route inconnue)"
		}
		log.Printf("%d %s", sw.status, route)
	})
}

// phpMap rend [] pour une table vide, comme PHP : c'est ce que les clients de Cospend reçoivent.
func phpMap[V any](m map[string]V) any {
	if len(m) == 0 {
		return []any{}
	}
	return m
}

func memberColor(m Member) map[string]int {
	hex := ""
	if m.Color != nil {
		hex = strings.TrimPrefix(*m.Color, "#")
	}
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if n, err := strconv.ParseUint(hex, 16, 32); err == nil && len(hex) == 6 {
		return map[string]int{"r": int(n >> 16), "g": int(n >> 8 & 0xff), "b": int(n & 0xff)}
	}
	// shortcut: couleur tirée du nom, pas celle de l'avatar invité de Nextcloud ; un membre
	// sans couleur choisie change donc de teinte à la bascule. À aligner si ça gêne.
	h := sha256.Sum256([]byte(m.Name))
	return map[string]int{"r": int(h[0]), "g": int(h[1]), "b": int(h[2])}
}

func memberJSON(m Member) map[string]any {
	return map[string]any{"id": m.ID, "name": m.Name, "weight": m.Weight, "activated": m.Activated,
		"lastchanged": m.LastChanged, "userid": m.UserID, "color": memberColor(m)}
}

// membersJSON : un invité n'a pas à connaître les identifiants de compte (comme apiMember).
func membersJSON(ms []Member, guest bool) []map[string]any {
	out := make([]map[string]any, 0, len(ms))
	for _, m := range ms {
		if guest {
			m.UserID = nil
		}
		out = append(out, memberJSON(m))
	}
	return out
}

func billJSON(b Bill, members map[int64]Member) map[string]any {
	owers := make([]map[string]any, 0, len(b.OwerIDs))
	for _, id := range b.OwerIDs {
		m := members[id]
		owers = append(owers, map[string]any{"id": id, "weight": m.Weight, "name": m.Name, "activated": m.Activated})
	}
	return map[string]any{
		"id": b.ID, "projectid": b.ProjectID, "amount": b.Amount, "what": b.What, "comment": b.Comment,
		"timestamp": b.Timestamp, "date": time.Unix(b.Timestamp, 0).UTC().Format("2006-01-02"),
		"payer_id": b.PayerID, "owers": owers, "owerIds": b.OwerIDs, "repeat": b.Repeat,
		"paymentmode": b.PaymentMode, "paymentmodeid": b.PaymentModeID, "categoryid": b.CategoryID,
		"lastchanged": b.LastChanged, "repeatallactive": b.RepeatAllActive, "repeatuntil": b.RepeatUntil,
		"repeatfreq": b.RepeatFreq, "deleted": b.Deleted,
	}
}

func (s *server) memberIndex(pid string) (map[int64]Member, []Member, error) {
	ms, err := s.st.Members(pid, 0)
	idx := make(map[int64]Member, len(ms))
	for _, m := range ms {
		idx[m.ID] = m
	}
	return idx, ms, err
}

func (s *server) balances(pid string) (map[int64]float64, []Member, error) {
	members, err := s.st.Members(pid, 0)
	if err != nil {
		return nil, nil, err
	}
	zero := int64(0)
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero})
	if err != nil {
		return nil, nil, err
	}
	return Balances(members, bills), members, nil
}

func balanceJSON(bal map[int64]float64) any {
	out := make(map[string]float64, len(bal))
	for id, v := range bal {
		out[strconv.FormatInt(id, 10)] = v
	}
	return phpMap(out)
}

func (s *server) labelsJSON(pid, table, sort string) (any, error) {
	labels, err := s.st.Labels(pid, table, sort)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, l := range labels {
		j := map[string]any{"id": l.ID, "projectid": pid, "name": l.Name, "color": l.Color, "icon": l.Icon, "order": l.Order}
		if table == "payment_modes" {
			j["old_id"] = l.OldID
		}
		out[strconv.FormatInt(l.ID, 10)] = j
	}
	return phpMap(out), nil
}

func (s *server) projectInfo(pid string, level int, guest bool) (map[string]any, error) {
	p, err := s.st.Project(pid)
	if err != nil {
		return nil, err
	}
	bal, members, err := s.balances(pid)
	if err != nil {
		return nil, err
	}
	active := []Member{}
	for _, m := range members {
		if m.Activated {
			active = append(active, m)
		}
	}
	zero, one := int64(0), int64(1)
	nb, err := s.st.CountBills(pid, BillFilter{Deleted: &zero})
	if err != nil {
		return nil, err
	}
	trash, err := s.st.CountBills(pid, BillFilter{Deleted: &one})
	if err != nil {
		return nil, err
	}
	total, err := s.st.TotalSpent(pid)
	if err != nil {
		return nil, err
	}
	cats, err := s.labelsJSON(pid, "categories", p.CategorySort)
	if err != nil {
		return nil, err
	}
	pms, err := s.labelsJSON(pid, "payment_modes", p.PaymentModeSort)
	if err != nil {
		return nil, err
	}
	shares, err := s.st.Shares(pid)
	if err != nil {
		return nil, err
	}
	if guest {
		shares, p.UserID = nil, sp("") // ni les comptes, ni les liens des autres invités
	}
	sharesOut := make([]map[string]any, 0, len(shares))
	for _, sh := range shares {
		j := map[string]any{"id": sh.ID, "accesslevel": sh.AccessLevel, "type": sh.Type}
		if sh.Type == "u" {
			j["userid"], j["name"], j["manually_added"] = sh.UserID, sh.UserID, sh.ManuallyAdded
		} else {
			j["label"], j["hasPassword"] = sh.Label, sh.Passwd != nil && *sh.Passwd != ""
			if level >= levelAdmin { // qui lit un jeton entre à la place de son invité, même après le retrait de son propre accès
				j["userid"] = sh.UserID
			}
		}
		sharesOut = append(sharesOut, j)
	}
	return map[string]any{
		"id": p.ID, "userid": p.UserID, "name": p.Name, "email": "", "autoexport": p.AutoEx,
		"lastchanged": p.LastChanged, "deletiondisabled": p.DeletionDisabled, "categorysort": p.CategorySort,
		"paymentmodesort": p.PaymentModeSort, "currencyname": p.CurrencyName, "archived_ts": p.ArchivedTs,
		"active_members": membersJSON(active, guest), "members": membersJSON(members, guest), "balance": balanceJSON(bal),
		"nb_bills": nb, "total_spent": total, "nb_trashbin_bills": trash, "shares": sharesOut,
		"currencies": []any{}, "categories": cats, "paymentmodes": pms, "myaccesslevel": level,
	}, nil
}

func (s *server) listProjects(w http.ResponseWriter, r *http.Request, uid string, _ params) {
	ids, err := s.st.ProjectIDsOf(uid)
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		level, err := s.st.AccessLevel(uid, id)
		if err != nil {
			serverError(w, err)
			return
		}
		info, err := s.projectInfo(id, level, false)
		if err != nil {
			serverError(w, err)
			return
		}
		out = append(out, info)
	}
	ocs(w, 200, out)
}

func sp(s string) *string { return &s }

var defaultCategories = []Label{
	{Name: sp("Courses"), Icon: sp("🛒"), Color: sp("#ffaa00")},
	{Name: sp("Restaurant"), Icon: sp("🍽"), Color: sp("#aa55ff")},
	{Name: sp("Logement"), Icon: sp("🏠"), Color: sp("#da8733")},
	{Name: sp("Factures"), Icon: sp("🧾"), Color: sp("#4aa6b0")},
	{Name: sp("Transport"), Icon: sp("🚆"), Color: sp("#0055ff")},
	{Name: sp("Loisirs"), Icon: sp("🎉"), Color: sp("#bf090c")},
	{Name: sp("Santé"), Icon: sp("💚"), Color: sp("#3c8d5a")},
	{Name: sp("Cadeaux"), Icon: sp("🎁"), Color: sp("#c44f93")},
}

// Les old_id sont les lettres que les anciens clients de Cospend envoient encore.
var defaultPaymentModes = []Label{
	{Name: sp("Carte bancaire"), Icon: sp("💳"), Color: sp("#ff7f50"), OldID: sp("c")},
	{Name: sp("Espèces"), Icon: sp("💵"), Color: sp("#556b2f"), OldID: sp("b")},
	{Name: sp("Chèque"), Icon: sp("🎫"), Color: sp("#a9a9a9"), OldID: sp("f")},
	{Name: sp("Virement"), Icon: sp("⇄"), Color: sp("#00ced1"), OldID: sp("t")},
	{Name: sp("Paiement en ligne"), Icon: sp("🌎"), Color: sp("#9932cc"), OldID: sp("o")},
}

func (s *server) createProject(w http.ResponseWriter, r *http.Request, uid string, p params) {
	id, name := p.str("id"), p.str("name")
	if id == nil || name == nil || *id == "" || *name == "" {
		fail(w, 400, "message", "id and name are required")
		return
	}
	if !okName(*name) {
		fail(w, 400, "message", "Invalid project name")
		return
	}
	// L'identifiant sert de segment d'URL : ce qui casse une route ou un chemin est refusé.
	if strings.ContainsAny(*id, "@/?#%\\ \t\n") || *id == "." || *id == ".." {
		fail(w, 400, "message", "Invalid project id")
		return
	}
	pid, err := s.newProject(uid, *id, *name)
	if err != nil {
		serverError(w, err)
		return
	}
	s.getProject(w, r, pctx{uid: uid, pid: pid, level: levelAdmin}, nil)
}

func (s *server) getProject(w http.ResponseWriter, r *http.Request, c pctx, _ params) {
	info, err := s.projectInfo(c.pid, c.level, c.uid == "")
	if errors.Is(err, errNotFound) {
		fail(w, 404, "error", "project not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, info)
}

func (s *server) editProject(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	proj, err := s.st.Project(c.pid)
	if err != nil {
		serverError(w, err)
		return
	}
	if v := p.str("name"); v != nil {
		if !okName(*v) {
			fail(w, 400, "name", "Name can't be empty or longer than 100 characters")
			return
		}
		proj.Name = *v
	}
	for _, f := range []struct {
		dst     *string
		allowed string
		key     string
		v       *string
	}{
		{&proj.AutoEx, frequencies, "autoexport", p.str("autoExport", "autoexport")},
		{&proj.CategorySort, "amur", "categorysort", p.str("categorySort", "categorysort")},
		{&proj.PaymentModeSort, "amur", "paymentmodesort", p.str("paymentModeSort", "paymentmodesort")},
	} {
		if f.v == nil || *f.v == "" {
			continue
		}
		if len(*f.v) != 1 || !strings.Contains(f.allowed, *f.v) {
			fail(w, 400, f.key, "Invalid value")
			return
		}
		*f.dst = *f.v
	}
	if v := p.bool("deletionDisabled", "deletiondisabled"); v != nil {
		proj.DeletionDisabled = *v
	}
	if v := p.str("currencyName", "currencyname"); v != nil {
		if !okText(*v, 32) {
			fail(w, 400, "currencyname", "Invalid value")
			return
		}
		proj.CurrencyName = v
		if *v == "" {
			proj.CurrencyName = nil
		}
	}
	if v := p.int("archivedTs", "archived_ts"); v != nil {
		switch *v {
		case 0: // « maintenant » dans Cospend
			now := s.now()
			proj.ArchivedTs = &now
		case -1: // désarchiver
			if proj.ArchivedTs != nil {
				if err := s.st.ResumeRepeats(proj.ID, time.Unix(s.now(), 0).Format("2006-01-02"), s.now()); err != nil {
					serverError(w, err)
					return
				}
			}
			proj.ArchivedTs = nil
		default:
			proj.ArchivedTs = v
		}
	}
	proj.LastChanged = s.now()
	if err := s.st.SaveProject(&proj, false); err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, "")
}

func (s *server) deleteProject(w http.ResponseWriter, r *http.Request, c pctx, _ params) {
	if err := s.st.DeleteProject(c.pid); err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, map[string]string{"message": "DELETED"})
}

func (s *server) getSettlement(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	bal, members, err := s.balances(c.pid)
	if err != nil {
		serverError(w, err)
		return
	}
	order := make([]int64, len(members))
	for i, m := range members {
		order[i] = m.ID
	}
	var plan []Transfer
	if center := p.int("centeredOn"); center != nil {
		plan = SettleCentered(bal, order, *center)
	} else {
		plan = Settle(bal, order)
	}
	var txs any // null quand personne ne doit rien, comme Cospend
	if plan != nil {
		list := make([]map[string]any, 0, len(plan))
		for _, t := range plan {
			list = append(list, map[string]any{"to": t.To, "amount": t.Amount, "from": t.From})
		}
		txs = list
	}
	ocs(w, 200, map[string]any{"transactions": txs, "balances": balanceJSON(bal)})
}

func (s *server) getMembers(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	since := int64(0)
	if v := p.int("lastChanged", "lastchanged"); v != nil {
		since = *v
	}
	ms, err := s.st.Members(c.pid, since)
	if err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, membersJSON(ms, c.uid == ""))
}

func validColor(c string) bool {
	hex := strings.TrimPrefix(c, "#")
	if len(hex) != 3 && len(hex) != 6 {
		return false
	}
	_, err := strconv.ParseUint(hex, 16, 32)
	return err == nil
}

func (s *server) memberNameTaken(pid, name string, except int64) (bool, error) {
	ms, err := s.st.Members(pid, 0)
	for _, m := range ms {
		if m.Name == name && m.ID != except {
			return true, err
		}
	}
	return false, err
}

func (s *server) createMember(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	name := p.str("name")
	if name == nil || *name == "" {
		fail(w, 400, "error", "Name field is required")
		return
	}
	if !okName(*name) || strings.Contains(*name, "/") {
		fail(w, 400, "error", "Invalid member name")
		return
	}
	m := Member{ProjectID: c.pid, Name: *name, Weight: 1, Activated: true, LastChanged: s.now()}
	if v := p.float("weight"); v != nil {
		m.Weight = *v
	}
	if !okWeight(m.Weight) {
		fail(w, 400, "error", "Weight is not a valid decimal value")
		return
	}
	if v := p.str("color"); v != nil && *v != "" {
		if !validColor(*v) {
			fail(w, 400, "error", "Invalid color value")
			return
		}
		m.Color = v
	}
	if v := p.int("active"); v != nil {
		m.Activated = *v != 0
	}
	if v := p.str("userId", "userid"); v != nil && *v != "" {
		m.UserID = v
	}
	taken, err := s.memberNameTaken(c.pid, m.Name, 0)
	if err != nil {
		serverError(w, err)
		return
	}
	if taken {
		fail(w, 400, "error", "This project already has this member")
		return
	}
	if err := s.st.SaveMember(&m); err != nil {
		serverError(w, err)
		return
	}
	if isPlain(w) { // hors OCS MoneyBuster lit l'identifiant nu : ServerResponse.java:147-150, VersatileProjectSyncClient.java:793
		ocs(w, 200, m.ID)
		return
	}
	ocs(w, 200, memberJSON(m))
}

func pathID(r *http.Request, name string) int64 {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return -1 // aucun identifiant n'est négatif : la recherche répondra « introuvable »
	}
	return n
}

func (s *server) editMember(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	m, err := s.st.Member(c.pid, pathID(r, "memberId"))
	if errors.Is(err, errNotFound) {
		fail(w, 400, "name", "This project have no such member")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	activated := p.bool("activated")
	if m.Activated && activated != nil && !*activated {
		// Désactiver un membre sans aucune dépense le supprime, comme dans Cospend.
		used, err := s.st.MemberHasBills(m.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		if !used {
			if err := s.st.DeleteMember(c.pid, m.ID); err != nil {
				serverError(w, err)
				return
			}
			ocs(w, 200, nil)
			return
		}
	}
	if v := p.str("name"); v != nil {
		if !okName(*v) || strings.Contains(*v, "/") {
			fail(w, 400, "name", "Invalid member name")
			return
		}
		taken, err := s.memberNameTaken(c.pid, *v, m.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		if taken {
			fail(w, 400, "name", "Name already exists")
			return
		}
		m.Name = *v
	}
	if v := p.str("color"); v != nil {
		if *v == "" {
			m.Color = nil
		} else if validColor(*v) {
			m.Color = v
		} else {
			fail(w, 400, "color", "Invalid value")
			return
		}
	}
	if v := p.float("weight"); v != nil {
		if !okWeight(*v) {
			fail(w, 400, "weight", "Not a valid decimal value")
			return
		}
		m.Weight = *v
	}
	if activated != nil {
		m.Activated = *activated
	}
	if v := p.str("userId", "userid"); v != nil {
		m.UserID = v
		if *v == "" {
			m.UserID = nil
		}
	}
	m.LastChanged = s.now()
	if err := s.st.SaveMember(&m); err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, memberJSON(m))
}

func (s *server) deleteMember(w http.ResponseWriter, r *http.Request, c pctx, _ params) {
	m, err := s.st.Member(c.pid, pathID(r, "memberId"))
	if errors.Is(err, errNotFound) {
		fail(w, 404, "error", "Not Found")
		return
	}
	if err == nil {
		var used bool
		if used, err = s.st.MemberHasBills(m.ID); err == nil {
			if !used {
				err = s.st.DeleteMember(c.pid, m.ID)
			} else if m.Activated {
				m.Activated, m.LastChanged = false, s.now()
				err = s.st.SaveMember(&m)
			}
		}
	}
	if err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, "")
}

func (s *server) getBills(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	// Lu avant les dépenses, une seconde en arrière : MoneyBuster redemande ce qui a changé après cette heure, et une
	// écriture arrivée pendant la lecture lui échapperait pour toujours.
	asOf := s.now() - 1
	zero := int64(0)
	f := BillFilter{Deleted: &zero, PayerID: p.int("payerId"), CategoryID: p.int("categoryId"), PaymentModeID: p.int("paymentModeId")}
	if v := p.int("deleted"); v != nil {
		f.Deleted = v
	}
	if v := p.int("lastChanged", "lastchanged"); v != nil {
		f.Since, f.HasSince = *v, true
	}
	if v := p.str("searchTerm"); v != nil {
		f.Search = *v
	}
	if v := p.bool("reverse"); v != nil {
		f.Reverse = *v
	}
	if v := p.int("limit"); v != nil && *v > 0 {
		f.Limit = *v
		if o := p.int("offset"); o != nil && *o > 0 {
			f.Offset = *o
		}
	}
	idx, _, err := s.memberIndex(c.pid)
	if err != nil {
		serverError(w, err)
		return
	}
	bills, err := s.st.Bills(c.pid, f)
	if err != nil {
		serverError(w, err)
		return
	}
	nb, err := s.st.CountBills(c.pid, f)
	if err != nil {
		serverError(w, err)
		return
	}
	ids, err := s.st.BillIDs(c.pid, f.Deleted)
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(bills))
	for _, b := range bills {
		out = append(out, billJSON(b, idx))
	}
	ocs(w, 200, map[string]any{"nb_bills": nb, "bills": out, "allBillIds": ids, "timestamp": asOf})
}

func (s *server) getBill(w http.ResponseWriter, r *http.Request, c pctx, _ params) {
	b, err := s.st.Bill(c.pid, pathID(r, "billId"))
	if errors.Is(err, errNotFound) {
		fail(w, 404, "error", "not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	idx, _, err := s.memberIndex(c.pid)
	if err != nil {
		serverError(w, err)
		return
	}
	ocs(w, 200, billJSON(b, idx))
}

// billInput applique les champs reçus à b, avec les règles de Cospend. Rend les
// bénéficiaires à enregistrer (nil : inchangés) ou le champ fautif et son message.
func (s *server) billInput(b *Bill, p params, create bool) (owers []int64, key, msg string, err error) {
	members, _, err := s.memberIndex(b.ProjectID)
	if err != nil {
		return nil, "", "", err
	}
	if v := p.str("repeat"); v != nil && *v != "" {
		if len(*v) != 1 || !strings.Contains(frequencies, *v) {
			return nil, "repeat", "Invalid value", nil
		}
		b.Repeat = *v
	} else if create {
		return nil, "repeat", "Invalid repeat value", nil
	}
	wasTs := b.Timestamp
	if v := p.int("timestamp"); v != nil {
		b.Timestamp = *v
	} else if d := p.str("date"); d != nil && *d != "" {
		t, perr := time.Parse("2006-01-02", *d)
		if perr != nil {
			return nil, "date", "Invalid value", nil
		}
		b.Timestamp = t.Unix()
	} else if create {
		return nil, "date", "Timestamp (or date) field is required", nil
	}
	if (create || b.Timestamp != wasTs) && !okTimestamp(b.Timestamp) { // une vieille date absurde déjà en base ne bloque pas le reste
		return nil, "date", "Invalid value", nil
	}
	if v := p.str("what"); v != nil {
		if !okText(*v, maxBillWhat) {
			return nil, "what", "Invalid value", nil
		}
		b.What = *v
	}
	if v := p.str("comment"); v != nil {
		if !okText(*v, maxComment) {
			return nil, "comment", "Invalid value", nil
		}
		b.Comment = *v
	}
	if v := p.float("amount"); v != nil {
		if !(math.Abs(*v) < 1e9) { // NaN refusé aussi
			return nil, "amount", "Invalid value", nil
		}
		b.Amount = *v
	} else if create {
		return nil, "amount", "amount is required", nil
	}
	if v := p.int("payer"); v != nil {
		if _, ok := members[*v]; !ok {
			return nil, "payer", "Not a valid choice", nil
		}
		b.PayerID = *v
	} else if create {
		return nil, "payer", "payer is required", nil
	}
	if v := p.str("payedFor", "payed_for"); v != nil && *v != "" {
		owers = []int64{}
		seen := map[int64]bool{} // répété 250 000 fois, un identifiant occuperait la base plus d'une seconde
		for part := range strings.SplitSeq(*v, ",") {
			id, perr := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if _, ok := members[id]; perr != nil || !ok {
				return nil, "payed_for", "Not a valid choice", nil
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			owers = append(owers, id)
		}
	} else if create {
		return nil, "payed_for", "payed_for is not valid", nil
	}
	// Les bornes de l'import. Une valeur déjà en base ne bloque pas le reste : MoneyBuster renvoie la dépense entière.
	if v := p.int("repeatFreq", "repeatfreq"); v != nil && *v != b.RepeatFreq {
		if *v < 0 || *v > 1000 {
			return nil, "repeatfreq", "Invalid value", nil
		}
		b.RepeatFreq = *v
	}
	if v := p.str("repeatUntil", "repeatuntil"); v != nil && (b.RepeatUntil == nil || *v != *b.RepeatUntil) {
		b.RepeatUntil = v
		if *v == "" {
			b.RepeatUntil = nil
		} else if _, perr := time.Parse("2006-01-02", *v); perr != nil {
			return nil, "repeatuntil", "Invalid value", nil
		}
	}
	if v := p.int("repeatAllActive", "repeatallactive"); v != nil {
		b.RepeatAllActive = min(max(*v, 0), 1)
	}
	if v := p.int("categoryId", "categoryid"); v != nil {
		if *v != b.CategoryID && *v != 0 && *v != categoryReimburse { // supprimée depuis la dernière synchronisation : sans catégorie
			if _, lerr := s.labelByID(b.ProjectID, "categories", *v); errors.Is(lerr, errNotFound) {
				*v = 0
			} else if lerr != nil {
				return nil, "", "", lerr
			}
		}
		b.CategoryID = *v
	}
	if !create {
		if v := p.int("deleted"); v != nil {
			b.Deleted = min(max(*v, 0), 1) // toute autre valeur la cacherait de la liste et de la corbeille
		}
	}
	// Le moyen de paiement arrive par identifiant (clients récents) ou par lettre (anciens) :
	// l'un fixe l'autre.
	pmID, pmOld := p.int("paymentModeId", "paymentmodeid"), p.str("paymentMode", "paymentmode")
	if pmOld != nil && !okText(*pmOld, 8) {
		return nil, "paymentmode", "Invalid value", nil
	}
	if pmID != nil || pmOld != nil {
		modes, lerr := s.st.Labels(b.ProjectID, "payment_modes", "a")
		if lerr != nil {
			return nil, "", "", lerr
		}
		if pmID != nil {
			if *pmID != b.PaymentModeID && !slices.ContainsFunc(modes, func(m Label) bool { return m.ID == *pmID }) {
				*pmID = 0
			}
			b.PaymentModeID, b.PaymentMode = *pmID, "n"
			for _, m := range modes {
				if m.ID == *pmID && m.OldID != nil && *m.OldID != "" {
					b.PaymentMode = *m.OldID
				}
			}
		} else {
			b.PaymentModeID, b.PaymentMode = 0, *pmOld
			for _, m := range modes {
				if m.OldID != nil && *m.OldID == *pmOld {
					b.PaymentModeID = m.ID
					break
				}
			}
		}
	}
	return owers, "", "", nil
}

func (s *server) createBill(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	if c.uid == "" {
		if full, err := s.guestFull(c.pid); err != nil {
			serverError(w, err)
			return
		} else if full {
			fail(w, 403, "message", "this project has too many expenses for a guest link")
			return
		}
	}
	b := Bill{ProjectID: c.pid, PaymentMode: "n", Repeat: "n", RepeatFreq: 1}
	owers, key, msg, err := s.billInput(&b, p, true)
	if err != nil {
		serverError(w, err)
		return
	}
	if key != "" {
		fail(w, 400, key, msg)
		return
	}
	b.LastChanged = s.now()
	if err := s.st.SaveBill(&b, owers); err != nil {
		serverError(w, err)
		return
	}
	s.recordAPI(c, "add", b)
	ocs(w, 200, b.ID)
}

func (s *server) editBill(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	defer s.lockBills(r)()
	b, err := s.st.Bill(c.pid, pathID(r, "billId"))
	if errors.Is(err, errNotFound) {
		fail(w, 400, "message", "There is no such bill")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	was, wasFreq, wasDeleted := b.Repeat, b.RepeatFreq, b.Deleted != 0
	owers, key, msg, err := s.billInput(&b, p, false)
	if err != nil {
		serverError(w, err)
		return
	}
	if key != "" {
		fail(w, 400, key, msg)
		return
	}
	if b.Deleted != 0 && !wasDeleted {
		proj, err := s.st.Project(c.pid)
		if err != nil {
			serverError(w, err)
			return
		}
		if proj.DeletionDisabled {
			fail(w, 403, "error", "project deletion is disabled")
			return
		}
	}
	// MoneyBuster renvoie la dépense entière : pas encore synchronisé, il remet la répétition que le passage horaire
	// a donnée à la suivante, et la série tournerait en double. La remettre exprès au même rythme se fait sur le site.
	if was == "n" && b.Repeat != "n" {
		handed, err := s.st.RepeatHanded(c.pid, b.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		if b.Repeat == handed && b.RepeatFreq == wasFreq { // un autre pas est un vrai choix
			b.Repeat = "n"
		}
	}
	b.LastChanged = s.now()
	if err := s.st.SaveBill(&b, owers); err != nil {
		serverError(w, err)
		return
	}
	s.recordAPI(c, "edit", b)
	ocs(w, 200, b.ID)
}

func (s *server) deleteBill(w http.ResponseWriter, r *http.Request, c pctx, p params) {
	proj, err := s.st.Project(c.pid)
	if err != nil {
		serverError(w, err)
		return
	}
	if proj.DeletionDisabled {
		fail(w, 403, "error", "project deletion is disabled")
		return
	}
	defer s.lockBills(r)()
	b, err := s.st.Bill(c.pid, pathID(r, "billId"))
	if errors.Is(err, errNotFound) {
		fail(w, 404, "error", "not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	toTrash := true
	if v := p.bool("moveToTrash"); v != nil {
		toTrash = *v
	}
	if !toTrash && c.uid == "" {
		fail(w, 403, "error", "a guest link cannot delete an expense for good")
		return
	}
	action := "delete"
	if toTrash && b.Deleted != 0 {
		ocs(w, 200, "OK") // déjà à la corbeille (autre téléphone, envoi répété) : elle y reste, contrairement à Cospend
		return
	}
	if toTrash {
		action = "trash"
		b.Deleted, b.LastChanged = 1, s.now()
		err = s.st.SaveBill(&b, nil)
	} else {
		err = s.st.DeleteBill(c.pid, b.ID, s.now())
	}
	if err != nil {
		serverError(w, err)
		return
	}
	s.recordAPI(c, action, b)
	ocs(w, 200, "OK") // MoneyBuster ne supprime la dépense en local que si le corps vaut « OK » (MoneyBusterServerSyncHelper.java:446)
}
