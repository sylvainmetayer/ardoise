package main

// Interface web : pages rendues par le serveur, sans JavaScript nécessaire. L'identité vient
// d'un en-tête posé par le proxy d'authentification (ou de -dev-user sur un poste).

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

//go:embed templates/*.html
var tplFS embed.FS

//go:embed static
var staticFS embed.FS

var tpl = template.Must(template.New("").Funcs(template.FuncMap{"money": money, "signed": signed, "dict": dict, "asset": asset}).ParseFS(tplFS, "templates/*.html"))

const (
	pageSize          = 50
	categoryReimburse = -11 // identifiant fixe de Cospend pour « Remboursement »
	cent              = 0.005
)

// suiteOverlap : la suite d'une liste demandée par static/suite.js (en-tête X-Suite) reprend les dernières lignes de la
// page d'avant. Une dépense supprimée entre deux chargements fait remonter les suivantes d'une page ; sans cela, la
// première de la suite passerait à la trappe. Le script écarte celles qu'il montre déjà.
func suiteOverlap(r *http.Request, pg int64) int64 {
	if pg > 0 && r.Header.Get("X-Suite") != "" {
		return 10
	}
	return 0
}

// dict passe plusieurs valeurs à un gabarit partiel.
func dict(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

// money écrit un montant à la française : 1 234,50 €, et « − » devant un montant négatif (import, MoneyBuster).
func money(f float64) string {
	c := int64(math.Round(math.Abs(f) * 100))
	whole := strconv.FormatInt(c/100, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + " " + whole[i:]
	}
	if f < 0 && c != 0 {
		whole = "−\u00a0" + whole
	}
	return fmt.Sprintf("%s,%02d €", whole, c%100)
}

func signed(f float64) string {
	f = roundBalance(f)
	switch {
	case f >= cent:
		return "+ " + money(f)
	case f <= -cent:
		return money(f)
	}
	return money(0)
}

func balanceClass(f float64) string {
	f = roundBalance(f)
	switch {
	case f >= cent:
		return "pos"
	case f <= -cent:
		return "neg"
	}
	return ""
}

// balanceCents : un solde ou un remboursement en centimes. Le demi-centime (un montant impair partagé à deux) va vers
// zéro : les deux voient la même somme, et après ce remboursement personne ne doit plus rien. La marge absorbe le bruit
// des flottants, qui sinon décide du sens. L'appli fait pareil (Calcul.kt).
func balanceCents(f float64) int64 {
	c := int64(math.Ceil(math.Abs(f)*100 - 0.5 - 1e-6))
	if f < 0 {
		return -c
	}
	return c
}

func roundBalance(f float64) float64 { return float64(balanceCents(f)) / 100 }

// amountText nettoie une saisie de montant : sans espaces (fines et insécables comprises) ni €, et la virgule devient un point.
var amountText = strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", "€", "", ",", ".")

// parseAmount accepte la virgule ou le point, et les espaces de milliers.
func parseAmount(s string) (float64, bool) {
	s = amountText.Replace(s)
	// Chiffres seuls : ParseFloat accepterait aussi « 1e3 » ou « 0x1p4 ». Au-delà d'un milliard, les soldes déborderaient.
	if strings.IndexFunc(s, func(r rune) bool { return !strings.ContainsRune("0123456789.+-", r) }) >= 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && math.Abs(f) < 1e9
}

type page struct {
	Title, Lang, Tab string
	Base             string // « /p/<projet> » pour un compte, « /i/<jeton> » pour un invité
	P                *Project
	Level            int
	Me               *Member
	Guest            bool
	User             string            // compte connecté, hors invités : non vide, la page charge le mode hors ligne (static/horsligne.js)
	Bare             bool              // pas de navigation dans l'en-tête : page ouverte dans la fenêtre intégrée d'une autre appli
	Sub              bool              // sous-page de l'onglet : l'onglet est le parent, pas la page courante
	Notice           string            // message de réussite après un formulaire, choisi dans notices
	Trashed          bool              // le message annonce une mise à la corbeille : un lien y mène
	State            string            // valeur de /etat au rendu : non vide, la page se recharge d'elle-même (static/live.js) quand elle change
	Refresh          template.HTMLAttr // attribut content d'une balise meta refresh : la page repart d'elle-même, sans script
	Demo             bool              // serveur de démonstration : un bandeau le dit, les formulaires refusés ne sont pas montrés
}

// T traduit une phrase écrite en français ; sans traduction, le français reste.
func (p page) T(s string) string {
	if p.Lang == "en" {
		if v, ok := en[s]; ok {
			return v
		}
	}
	return s
}

func (p page) Tf(format string, a ...any) string { return fmt.Sprintf(p.T(format), a...) }

func (p page) Can(min int) bool { return p.Level >= min }

// Cur marque l'onglet de la page : « page » sur l'onglet lui-même, « true » sur son parent quand on est sur une sous-page.
func (p page) Cur(tab string) template.HTMLAttr {
	switch {
	case p.Tab != tab:
		return ""
	case p.Sub:
		return ` aria-current="true"`
	}
	return ` aria-current="page"`
}

// notices : les messages de réussite que ?ok= peut afficher. Une valeur absente de la liste n'affiche rien,
// et jamais un texte venu de l'adresse.
var notices = map[string]string{
	"created": "Projet créé.", "added": "Dépense enregistrée.", "added-nopiece": "Dépense enregistrée, mais sa pièce jointe n’a pas pu l’être : ouvre la dépense pour la joindre.", "edited": "Dépense modifiée.", "bulk": "Dépenses modifiées.", "added-many": "Dépenses ajoutées.", "sorted-none": "Aucune catégorie choisie, rien n’a changé.", "sorted": "Tri terminé, rien n’a été ajouté.", "sorted-before": "Ces opérations étaient déjà triées.", "trashed": "Dépense mise à la corbeille.",
	"settled": "Remboursement noté.", "member-added": "Personne ajoutée.", "member-saved": "Personne enregistrée.",
	"linked": "Personne liée à ton compte.", "renamed": "Projet renommé.", "shared": "Partage enregistré.",
	"link-added": "Lien d’invité créé.", "link-removed": "Lien d’invité retiré.", "ntfy": "Notifications enregistrées.", "budgets": "Plafonds enregistrés.",
	"restored": "Dépense restaurée.", "purged": "Dépense supprimée pour de bon.", "emptied": "Corbeille vidée.",
	"password-removed": "Mot de passe d’appli retiré.", "imported": "Projet importé.",
	"remind": "Rappel enregistré.", "moved": "Dépense déplacée ici.",
	"attached": "Pièce jointe enregistrée.", "detached": "Pièce jointe retirée.",
	"repeat-stopped": "Répétition arrêtée.", "repeat-skipped": "Prochaine date sautée.", "repeat-unskipped": "La date sautée est remise.",
	"archived": "Projet archivé.", "unarchived": "Projet sorti des archives.",
	"label-added": "Ligne ajoutée.", "label-saved": "Ligne enregistrée.", "label-removed": "Ligne supprimée.",
}

// done renvoie vers la page d'arrivée avec le code du message à y afficher.
func done(w http.ResponseWriter, r *http.Request, to, code string) error {
	return seeOther(w, r, to+"?ok="+code)
}

type wctx struct {
	uid     string
	actor   string // qui agit, tel que le journal l'écrit
	page    page
	members []Member
	budgets []budgetRow // formulaire des plafonds renvoyé avec ses erreurs ; nil : relu de la base
	at      string      // réglages : le formulaire refusé, pour montrer l'erreur à côté de son champ
	atParts bool        // l'erreur porte sur les parts, pas sur le nom : c'est là que va le curseur
}

type whandler func(w http.ResponseWriter, r *http.Request, c wctx) error

func (s *server) render(w http.ResponseWriter, status int, name string, data any) error {
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, name, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := buf.WriteTo(w)
	return err
}

const webCSP = "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// ocrCSP : la page de saisie d'une dépense exécute en plus le moteur de lecture de ticket, compilé en WebAssembly.
const ocrCSP = webCSP + "; script-src 'self' 'wasm-unsafe-eval'"

// ocrFiles : les seuls fichiers servis depuis -ocr-dir.
var ocrFiles = map[string]bool{"ort.wasm.min.js": true, "ort-wasm-simd-threaded.mjs": true, "ort-wasm-simd-threaded.wasm": true, "det.ort": true, "rec.ort": true, "chars.txt": true}

func (s *server) errorPage(w http.ResponseWriter, pg page, status int, title, msg string) {
	err := s.render(w, status, "erreur.html", struct {
		page
		Message string
	}{page{Title: pg.T(title), Lang: pg.Lang, Base: pg.Base, Guest: pg.Guest, Demo: s.demo}, pg.T(msg)})
	if err != nil {
		log.Printf("page d'erreur : %v", err)
	}
}

// langOf : le choix fait dans les réglages, sinon la langue du navigateur ; français par défaut.
func langOf(r *http.Request) string {
	if ck, err := r.Cookie("lang"); err == nil && (ck.Value == "fr" || ck.Value == "en") {
		return ck.Value
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "en") {
		return "en"
	}
	return "fr"
}

func (s *server) webUser(r *http.Request) string {
	if s.userHeader != "" {
		if v := strings.TrimSpace(r.Header.Get(s.userHeader)); v != "" {
			return v
		}
	}
	return s.devUser
}

// web identifie la personne (compte derrière le proxy, ou invité par son lien), charge le projet
// et vérifie le niveau d'accès.
func (s *server) web(need int, h whandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", webCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-cache") // pages de comptes et de liens d'invité : jamais gardées par un cache partagé
		limit := int64(1 << 20)
		if r.Pattern == importPath {
			limit = importMax + importSlack
		} else if strings.HasSuffix(r.Pattern, pieceSuffix) && r.Method == http.MethodPost {
			limit = pieceMax + pieceSlack
		} else if r.Method == http.MethodPost && strings.HasSuffix(r.Pattern, "/ajouter") && isMultipart(r) {
			limit = pieceMax + pieceSlack // la saisie d'une dépense avec sa pièce ; les autres envois restent à 1 Mo
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		c := wctx{page: page{Lang: langOf(r), Demo: s.demo}}
		if r.Method == http.MethodGet {
			c.page.Notice = c.page.T(notices[r.URL.Query().Get("ok")])
			c.page.Trashed = r.URL.Query().Get("ok") == "trashed"
		}
		pid, level := r.PathValue("pid"), 0
		var linkMember *int64
		var err error
		if tok := r.PathValue("token"); tok != "" {
			// Le jeton est dans l'adresse : elle ne doit partir vers aucun autre site.
			w.Header().Set("Referrer-Policy", "no-referrer")
			ip, now := s.clientIP(r), s.now()
			if s.fails.blocked(ip, now) {
				s.errorPage(w, c.page, http.StatusTooManyRequests, "Trop d’essais", "Trop de liens inconnus depuis cette adresse. Réessaie dans dix minutes.")
				return
			}
			sh, lerr := s.st.LinkShare(tok)
			// Un lien importé de Cospend avec mot de passe ne s'ouvre que par MoneyBuster, qui le demande.
			if lerr == nil && sh.Passwd != nil && *sh.Passwd != "" {
				lerr = errNotFound
			}
			if errors.Is(lerr, errNotFound) {
				s.fails.fail(ip, now)
				s.errorPage(w, c.page, http.StatusNotFound, "Lien inconnu", "Ce lien d’invité n’existe pas ou a été retiré.")
				return
			}
			if err = lerr; err == nil {
				// Un invité saisit et lit ; les personnes, les partages et les réglages restent aux comptes.
				pid, level = sh.ProjectID, min(sh.AccessLevel, levelParticipant)
				c.page.Guest, c.page.Base, c.actor = true, "/i/"+url.PathEscape(tok), "invité"
				if linkMember, err = s.st.LinkMember(sh.ID); err == nil {
					c.actor, err = s.linkActor(sh) // le même nom que par l'API : la personne du lien, sinon son libellé
				}
			}
		} else {
			w.Header().Set("Referrer-Policy", "same-origin")
			if c.uid = s.webUser(r); c.uid == "" {
				s.errorPage(w, c.page, http.StatusUnauthorized, "Connexion requise", "Ardoise ne sait pas qui tu es : passe par l’adresse habituelle.")
				return
			}
			c.actor, c.page.User = c.uid, c.uid
			if _, seen := s.seen.Load(c.uid); !seen {
				if err = s.st.EnsureUser(c.uid); err == nil {
					s.seen.Store(c.uid, true)
				}
			}
			if err == nil && pid != "" {
				level, err = s.st.AccessLevel(c.uid, pid)
				c.page.Base = "/p/" + url.PathEscape(pid)
			}
		}
		if err == nil && pid != "" {
			if level < levelViewer {
				c.page.Base = ""
				// Même page que le projet existe ou non.
				s.errorPage(w, c.page, http.StatusNotFound, "Projet introuvable", "Ce projet n’existe pas, ou il n’est pas partagé avec toi.")
				return
			}
			if level < need {
				s.errorPage(w, c.page, http.StatusForbidden, "Action non permise", "Ton accès à ce projet ne permet pas cette action.")
				return
			}
			var p Project
			if p, err = s.st.Project(pid); err == nil {
				c.page.P, c.page.Level = &p, level
				if c.members, err = s.st.Members(pid, 0); err == nil {
					for i, m := range c.members {
						if (linkMember != nil && m.ID == *linkMember) || (c.uid != "" && m.UserID != nil && *m.UserID == c.uid) {
							c.page.Me = &c.members[i]
							break
						}
					}
				}
			}
		}
		if err == nil {
			err = h(w, r, c)
		}
		if err != nil {
			log.Printf("erreur interne : %v", err)
			s.errorPage(w, c.page, http.StatusInternalServerError, "Erreur", "Quelque chose a cassé de notre côté. Réessaie dans un instant.")
		}
	})
}

// withNotFound habille l'adresse inconnue d'une page du web. L'API (Nextcloud, Cospend) garde la réponse brute du mux :
// /index.php/avatar/… doit rester une erreur, MoneyBuster décode toute réponse inférieure à 400 comme une image.
func (s *server) withNotFound(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.Path; r.Method == http.MethodGet || r.Method == http.MethodHead {
			api := false
			for _, x := range []string{"/ocs", "/index.php", "/remote.php", "/status.php"} {
				api = api || p == x || strings.HasPrefix(p, x+"/")
			}
			// Une route qui n'existe qu'en POST garde son 405 : le mux rend aussi un motif vide pour elle.
			post := r.Clone(r.Context())
			post.Method = http.MethodPost
			_, pattern := mux.Handler(r)
			_, postPattern := mux.Handler(post)
			if pattern == "" && postPattern == "" && !api {
				// Sans identité : la page ne dit rien de l'appli, ni lien vers les projets.
				pg := page{Lang: langOf(r), Base: "/", Guest: s.webUser(r) == ""}
				w.Header().Set("Content-Security-Policy", webCSP)
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.Header().Set("Cache-Control", "private, no-cache")
				s.errorPage(w, pg, http.StatusNotFound, "Page introuvable", "Cette adresse ne mène à aucune page d’Ardoise.")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) webRoutes(mux *http.ServeMux) {
	// Les formulaires s'appuient sur la session du proxy : une page d'un autre site ne doit pas pouvoir les poster.
	cop := http.NewCrossOriginProtection()
	get := func(path string, min int, h whandler) { mux.Handle("GET "+path, s.web(min, h)) }
	post := func(path string, min int, h whandler) { mux.Handle("POST "+path, cop.Handler(s.web(min, h))) }
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") { // pas de liste des fichiers d'un dossier
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		if _, ver := staticIndex(); r.URL.Query().Get("v") == ver { // adresse à empreinte (asset) : son contenu ne changera pas
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		// Le moteur et les modèles de lecture de ticket, hors du binaire : sous /static/, déjà ouvert aux invités.
		if name, ok := strings.CutPrefix(r.URL.Path, "/static/ocr/"); ok {
			if s.ocrDir == "" || !ocrFiles[name] {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=604800") // 16 Mo : gardés une semaine par le navigateur
			if strings.HasSuffix(name, ".ort") {
				w.Header().Set("Content-Type", "application/octet-stream")
			}
			http.ServeFile(w, r, filepath.Join(s.ocrDir, name))
			return
		}
		if strings.HasSuffix(r.URL.Path, ".webmanifest") {
			w.Header().Set("Content-Type", "application/manifest+json") // Go ne connaît pas cette extension
		}
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "User-agent: *\nDisallow: /\n")
	})
	mux.HandleFunc("GET /sw.js", s.serveSW)
	get("/hors-ligne", 0, s.webOffline)
	get("/{$}", 0, s.webHome)
	get("/projets", 0, s.webProjects)
	post("/projets", 0, s.webNewProject)
	post("/projets/importer", 0, s.webImportProject)
	// Les pages d'un projet existent deux fois : pour un compte, et pour un invité par son lien.
	both := func(reg func(string, int, whandler), path string, need int, h whandler) {
		reg("/p/{pid}"+path, need, h)
		reg("/i/{token}"+path, need, h)
	}
	both(get, "", levelViewer, s.webBills)
	both(get, "/soldes", levelViewer, s.webBalances)
	both(get, "/soldes/{mid}", levelViewer, s.webBalanceOf)
	both(get, "/etat", levelViewer, s.webState)
	both(post, "/rembourser", levelParticipant, s.webReimburse)
	both(get, "/ajouter", levelParticipant, s.webBillForm)
	both(post, "/phrase", levelParticipant, s.webPhrase)
	both(get, "/doublon", levelParticipant, s.webSimilar)
	both(post, "/ajouter", levelParticipant, s.webSaveBill)
	both(get, "/d/{bid}", levelViewer, s.webBillForm)
	both(post, "/d/{bid}", levelParticipant, s.webSaveBill)
	both(post, "/d/{bid}/supprimer", levelParticipant, s.webDeleteBill)
	both(post, "/d/{bid}/repetition", levelParticipant, s.webRepeatAct)
	both(post, "/lot", levelParticipant, s.webBulk)
	both(get, "/ranger", levelParticipant, s.webUnsorted)
	both(post, "/ranger", levelParticipant, s.webSortUnsorted)
	get("/p/{pid}/actual", levelParticipant, s.webActual) // comptes seulement : pas de route /i/
	post("/p/{pid}/actual", levelParticipant, s.webActualFile)
	post("/p/{pid}/actual/ajouter", levelParticipant, s.webActualAdd)
	both(get, pieceSuffix, levelViewer, s.webPiece)
	both(post, pieceSuffix, levelParticipant, s.webAttach)
	both(post, pieceSuffix+"/supprimer", levelParticipant, s.webDetach)
	// Les réglages : un menu, et une page par ligne. Une page que le menu ne montre pas est refusée ici.
	both(get, "/reglages", levelViewer, s.webSettings(""))
	both(get, "/reglages/personnes", levelViewer, s.webSettings("personnes"))
	for section, need := range map[string]int{"listes": levelMaintainer, "acces": levelAdmin, "plafonds": levelAdmin, "notifications": levelAdmin, "projet": levelAdmin} {
		get("/p/{pid}/reglages/"+section, need, s.webSettings(section))
	}
	both(post, "/langue", levelViewer, s.webSetLang)
	both(get, "/stats", levelViewer, s.webStats)
	both(get, "/journal", levelViewer, s.webJournal)
	both(get, "/export.csv", levelViewer, s.webExport)
	both(get, "/corbeille", levelViewer, s.webTrash)
	both(get, "/repetees", levelViewer, s.webRepeats)
	both(post, "/corbeille/{bid}/restaurer", levelParticipant, s.webRestoreBill)
	both(post, "/corbeille/{bid}/supprimer", levelParticipant, s.webPurgeBill)
	get("/p/{pid}/export.json", levelAdmin, s.webExportJSON)
	post("/p/{pid}/corbeille/vider", levelMaintainer, s.webEmptyTrash)
	post("/p/{pid}/membres", levelMaintainer, s.webSaveMember)
	post("/p/{pid}/moi", levelParticipant, s.webClaimMember)
	post("/p/{pid}/nom", levelAdmin, s.webRenameProject)
	post("/p/{pid}/partages", levelAdmin, s.webSetShare)
	post("/p/{pid}/liens", levelAdmin, s.webNewLink)
	post("/p/{pid}/liens/{sid}/supprimer", levelAdmin, s.webDeleteLink)
	post("/p/{pid}/ntfy", levelAdmin, s.webSetNtfy)
	post("/p/{pid}/rappel", levelAdmin, s.webSetRemind)
	post("/p/{pid}/d/{bid}/deplacer", levelParticipant, s.webMoveBill) // comptes seulement : pas de route /i/
	post("/p/{pid}/budgets", levelAdmin, s.webSetBudgets)
	post("/p/{pid}/archiver", levelAdmin, s.webArchive)
	for seg, table := range labelSegments {
		post("/p/{pid}/"+seg, levelMaintainer, s.webSaveLabel(seg, table))
		post("/p/{pid}/"+seg+"/{lid}/supprimer", levelMaintainer, s.webDeleteLabel(seg, table))
	}
	get("/p/{pid}/liens/{sid}/qr.png", levelAdmin, s.webLinkQR)
	get("/index.php/login/flow", 0, s.webLoginFlow)
	post("/index.php/login/flow", 0, s.webLoginFlowDone)
	get("/compte", 0, s.webAccount)
	get("/compte/appli", 0, s.webAppLogin)
	post("/compte/appli", 0, s.webAppLoginDone)
	post("/langue", 0, s.webSetLang)
	post("/compte/mots-de-passe", 0, s.webNewAppPassword)
	post("/compte/mots-de-passe/{id}/supprimer", 0, s.webDeleteAppPassword)
}

func seeOther(w http.ResponseWriter, r *http.Request, to string) error {
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}

func (s *server) webHome(w http.ResponseWriter, r *http.Request, c wctx) error {
	if ck, err := r.Cookie("projet"); err == nil {
		pid, _ := url.QueryUnescape(ck.Value)
		if level, err := s.st.AccessLevel(c.uid, pid); err == nil && level >= levelViewer {
			return seeOther(w, r, "/p/"+url.PathEscape(pid))
		}
	}
	return seeOther(w, r, "/projets")
}

type projectItem struct {
	P     Project
	Mine  float64
	HasMe bool
	Class string
}

func (s *server) projectsPage(w http.ResponseWriter, c wctx, status int, errMsg string) error {
	ids, err := s.st.ProjectIDsOf(c.uid)
	if err != nil {
		return err
	}
	data := struct {
		page
		Active, Archived []projectItem
		Error, Total     string // Total : la phrase « En tout… », vide sans personne rattachée
	}{page: c.page, Error: errMsg}
	total, anyMe := 0.0, false
	data.Title = c.page.T("Projets")
	for _, id := range ids {
		p, err := s.st.Project(id)
		if err != nil {
			return err
		}
		bal, members, err := s.balances(id)
		if err != nil {
			return err
		}
		it := projectItem{P: p}
		if it.Mine, it.HasMe = balanceOfAccount(bal, members, c.uid); it.HasMe {
			it.Class = balanceClass(it.Mine)
		}
		if p.ArchivedTs != nil {
			data.Archived = append(data.Archived, it)
		} else {
			data.Active = append(data.Active, it)
			if it.HasMe {
				total, anyMe = total+roundBalance(it.Mine), true
			}
		}
	}
	if anyMe {
		switch balanceClass(total) {
		case "pos":
			data.Total = c.page.Tf("En tout : on te doit %s", money(total))
		case "neg":
			data.Total = c.page.Tf("En tout : tu dois %s", money(-total))
		default:
			data.Total = c.page.T("En tout : tu es à l’équilibre")
		}
	}
	return s.render(w, status, "projets.html", data)
}

// balanceOfAccount : le solde de la personne liée au compte ; faux si le projet ne l'a rattaché à personne.
func balanceOfAccount(bal map[int64]float64, members []Member, uid string) (float64, bool) {
	for _, m := range members {
		if m.UserID != nil && *m.UserID == uid {
			return bal[m.ID], true
		}
	}
	return 0, false
}

func (s *server) webProjects(w http.ResponseWriter, r *http.Request, c wctx) error {
	return s.projectsPage(w, c, http.StatusOK, c.page.T(""))
}

// slug fait d'un nom un identifiant de projet utilisable dans une URL.
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	if id := strings.Trim(b.String(), "-"); id != "" {
		return id
	}
	return "projet"
}

// newProject crée le projet sous un identifiant libre, avec les catégories et moyens de paiement par défaut.
func (s *server) newProject(uid, wantID, name string) (string, error) {
	pid := wantID
	for i := 1; ; i++ {
		if _, err := s.st.Project(pid); errors.Is(err, errNotFound) {
			break
		} else if err != nil {
			return "", err
		}
		pid = wantID + "-" + strconv.Itoa(i)
	}
	proj := Project{ID: pid, Name: name, UserID: &uid, CategorySort: "a", PaymentModeSort: "a", AutoEx: "n", LastChanged: s.now()}
	if err := s.st.SaveProject(&proj, true); err != nil {
		return "", err
	}
	for table, labels := range map[string][]Label{"categories": defaultCategories, "payment_modes": defaultPaymentModes} {
		for i, l := range labels {
			l.Order = int64(i)
			if err := s.st.AddLabel(pid, table, l); err != nil {
				return "", err
			}
		}
	}
	return pid, nil
}

func (s *server) webNewProject(w http.ResponseWriter, r *http.Request, c wctx) error {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 100 {
		return s.projectsPage(w, c, http.StatusUnprocessableEntity, c.page.T("Donne un nom au projet (100 caractères au plus)."))
	}
	pid, err := s.newProject(c.uid, slug(name), name)
	if err != nil {
		return err
	}
	// Qui crée le projet en fait partie : son solde s'affiche dès la première dépense.
	me := Member{ProjectID: pid, Name: c.uid, Weight: 1, Activated: true, UserID: &c.uid, LastChanged: s.now()}
	if err := s.st.SaveMember(&me); err != nil {
		return err
	}
	return done(w, r, "/p/"+url.PathEscape(pid)+"/reglages/personnes", "created")
}

var (
	weekdays = []string{"dimanche", "lundi", "mardi", "mercredi", "jeudi", "vendredi", "samedi"}
	months   = []string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
)

func dayLabel(pg page, t, now time.Time) string {
	y, m, d := t.Date()
	if ny, nm, nd := now.Date(); y == ny && m == nm && d == nd {
		return pg.T("Aujourd’hui")
	}
	if yy, ym, yd := now.AddDate(0, 0, -1).Date(); y == yy && m == ym && d == yd {
		return pg.T("Hier")
	}
	if pg.Lang == "en" {
		if y != now.Year() {
			return t.Format("Monday 2 January 2006")
		}
		return t.Format("Monday 2 January")
	}
	label := fmt.Sprintf("%s %d %s", weekdays[t.Weekday()], d, months[m-1])
	if d == 1 {
		label = fmt.Sprintf("%s 1er %s", weekdays[t.Weekday()], months[m-1])
	}
	if y != now.Year() {
		label += " " + strconv.Itoa(y)
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

func weightOf(m Member) float64 {
	if m.Weight == 0 {
		return 1
	}
	return m.Weight
}

type billRow struct {
	ID                int64
	What, Meta, Share string
	Icon              string
	Amount            float64
	Piece             bool   // la dépense a une pièce jointe
	Flag              string // « Nouvelle » ou « Modifiée » : ajoutée ou changée par d'autres depuis le passage précédent
}

type billDay struct {
	Label string
	Rows  []billRow
}

func joinNames(names []string, and string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " " + and + " " + names[len(names)-1]
}

// describe dit qui a payé et pour qui, et la part de la personne connectée.
func describe(pg page, b Bill, idx map[int64]Member, active int, me *Member) (meta, share string) {
	payer := pg.Tf("%s a payé", idx[b.PayerID].Name)
	if me != nil && b.PayerID == me.ID {
		payer = pg.T("Tu as payé")
	}
	var names []string
	var total, mine float64
	activeOwers := 0
	for _, id := range b.OwerIDs {
		m, ok := idx[id]
		if !ok {
			continue
		}
		total += weightOf(m)
		if m.Activated {
			activeOwers++
		}
		if me != nil && id == me.ID {
			mine = weightOf(m)
			names = append(names, pg.T("toi"))
		} else {
			names = append(names, m.Name)
		}
	}
	forWho := pg.Tf("pour %s", joinNames(names, pg.T("et")))
	switch {
	case len(names) > 1 && activeOwers == active:
		forWho = pg.T("pour tous")
	case len(names) > 3:
		forWho = pg.Tf("pour %d personnes", len(names))
	}
	if me != nil {
		share = pg.T("pas pour toi")
		if mine > 0 {
			share = pg.Tf("ta part %s", money(b.Amount*mine/total))
		}
	}
	return payer + ", " + forWho, share
}

// webState rend une valeur qui change à chaque modification du projet : la page qui l'a lue sait si elle est périmée.
func (s *server) webState(w http.ResponseWriter, r *http.Request, c wctx) error {
	st, err := s.st.State(c.page.P.ID)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, err = io.WriteString(w, st)
	return err
}

// billFilterOf lit la recherche et les filtres de la liste, dans l'adresse ou dans un formulaire.
func billFilterOf(v url.Values) (BillFilter, url.Values) {
	zero := int64(0)
	filter := BillFilter{Deleted: &zero, Search: strings.TrimSpace(v.Get("q")), Reverse: true}
	picked := url.Values{}
	for name, dst := range map[string]**int64{"payer": &filter.PayerID, "who": &filter.PersonID, "cat": &filter.CategoryID, "pm": &filter.PaymentModeID} {
		if id, err := strconv.ParseInt(v.Get(name), 10, 64); err == nil && id != 0 {
			*dst = &id
			picked.Set(name, strconv.FormatInt(id, 10))
		}
	}
	if v.Get("cat") == "none" { // 0 veut dire « toutes » : « sans catégorie » a son mot
		none := int64(0)
		filter.CategoryID, picked["cat"] = &none, []string{"none"}
	}
	// Du jour entier de début au jour entier de fin, en heure locale : comme la période des statistiques.
	for name, dst := range map[string]*int64{"du": &filter.From, "au": &filter.Before} {
		if d, err := time.ParseInLocation("2006-01-02", v.Get(name), time.Local); err == nil {
			if name == "au" {
				d = d.AddDate(0, 0, 1)
			}
			*dst = d.Unix()
			picked.Set(name, v.Get(name))
		}
	}
	return filter, picked
}

// listQuery rend les paramètres d'adresse de la liste : recherche, filtres, mode sélection.
func listQuery(q string, picked url.Values, sel bool) url.Values {
	v := url.Values{}
	for k := range picked {
		v.Set(k, picked.Get(k))
	}
	if q != "" {
		v.Set("q", q)
	}
	if sel {
		v.Set("sel", "1")
	}
	return v
}

// pageOf lit ?page= : jamais négatif, et plafonné pour que page*pageSize ne déborde pas (une adresse écrite à la main faisait paniquer la page).
func pageOf(r *http.Request) int64 {
	pg, _ := strconv.ParseInt(r.URL.Query().Get("page"), 10, 64)
	return min(max(pg, 0), 1<<30)
}

func (s *server) webBills(w http.ResponseWriter, r *http.Request, c wctx) error {
	pid := c.page.P.ID
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	pg := pageOf(r)
	filter, picked := billFilterOf(r.URL.Query())
	over := suiteOverlap(r, pg)
	filter.Limit, filter.Offset = pageSize+over+1, pg*pageSize-over
	// Mode sélection : des cases à cocher à la place des liens, pour modifier plusieurs dépenses d'un coup.
	sel := r.URL.Query().Get("sel") == "1" && c.page.Level >= levelParticipant
	bills, err := s.st.Bills(pid, filter)
	if err != nil {
		return err
	}
	cats, err := s.st.Labels(pid, "categories", "a")
	if err != nil {
		return err
	}
	pms, err := s.st.Labels(pid, "payment_modes", "a")
	if err != nil {
		return err
	}
	data := struct {
		page
		Members                  []Member
		Categories, PaymentModes []Label
		Picked                   url.Values
		HasMembers               bool
		Mine                     float64
		MineWord, MineClass      string
		Query, Prev, Next        string
		Days                     []billDay
		Found                    int64   // nombre de dépenses qui répondent à la recherche ou aux filtres
		FoundTotal               float64 // leur total, remboursements exclus
		Select                   bool    // mode sélection
		SelectURL                string
		PageNo                   int64
		Unsorted                 int64 // dépenses sans catégorie, à ranger (web_ranger.go)
		ToSort                   int   // opérations déposées par l'API, à trier (inbox.go)
		Fresh                    int   // dépenses du projet ajoutées ou modifiées par d'autres depuis le passage précédent
	}{page: c.page, Select: sel, PageNo: pg, Members: c.members, Categories: cats, PaymentModes: pms, Picked: picked, HasMembers: len(c.members) > 0, Query: q}
	data.Title, data.Tab = c.page.P.Name, "depenses"
	if data.State, err = s.st.State(pid); err != nil {
		return err
	}
	if q != "" || len(picked) > 0 || sel {
		if data.Found, data.FoundTotal, err = s.st.CountFound(pid, filter); err != nil {
			return err
		}
	}
	if c.page.Can(levelParticipant) && len(cats) > 0 {
		zero := int64(0)
		if data.Unsorted, _, err = s.st.CountFound(pid, BillFilter{Deleted: &zero, CategoryID: &zero}); err != nil {
			return err
		}
	}
	link := func(n int64) string {
		v := listQuery(q, picked, sel)
		if n > 0 {
			v.Set("page", strconv.FormatInt(n, 10))
		}
		if len(v) == 0 {
			return c.page.Base
		}
		return c.page.Base + "?" + v.Encode()
	}
	if len(bills) > int(pageSize+over) {
		bills, data.Next = bills[:pageSize+over], link(pg+1)
	}
	if pg > 0 {
		data.Prev = link(pg - 1)
	}
	// Le bouton passe d'un mode à l'autre en gardant la recherche ; il repart de la première page.
	data.SelectURL = c.page.Base
	if v := listQuery(q, picked, !sel); len(v) > 0 {
		data.SelectURL += "?" + v.Encode()
	}
	if data.Days, err = s.billDays(c, bills, cats, pms, nil); err != nil {
		return err
	}
	// Un compte seulement : un lien d'invité n'a pas d'identité pour se souvenir de son passage.
	if c.uid != "" {
		if c.page.Level >= levelParticipant {
			if data.ToSort, err = s.st.InboxCount(pid, c.uid); err != nil {
				return err
			}
		}
		_, cerr := r.Cookie("auto") // posé pour quelques secondes par live.js avant son rechargement
		prev, err := s.st.Visit(pid, c.uid, s.now(), cerr == nil)
		if err != nil {
			return err
		}
		fresh, err := s.st.Fresh(pid, c.uid, prev)
		if err != nil {
			return err
		}
		if pg == 0 && q == "" && len(picked) == 0 && !sel { // une liste filtrée ne montre pas forcément ces dépenses
			data.Fresh = len(fresh)
		}
		for _, d := range data.Days {
			for i, row := range d.Rows {
				if born, ok := fresh[row.ID]; ok {
					d.Rows[i].Flag = c.page.T(map[bool]string{true: "Nouvelle", false: "Modifiée"}[born])
				}
			}
		}
	}
	if c.page.Me != nil {
		bal, _, err := s.balances(pid)
		if err != nil {
			return err
		}
		data.Mine, data.MineClass = bal[c.page.Me.ID], balanceClass(bal[c.page.Me.ID])
		data.MineWord = c.page.T(map[string]string{"pos": "On te doit", "neg": "Tu dois", "": "Tu es à jour"}[data.MineClass])
	}
	// Échappé : un identifiant de projet peut porter des lettres accentuées, qu'un cookie n'accepte pas.
	if !c.page.Guest {
		http.SetCookie(w, &http.Cookie{Name: "projet", Value: url.QueryEscape(pid), Path: "/", MaxAge: 365 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	return s.render(w, http.StatusOK, "depenses.html", data)
}

// billDays range les dépenses par jour, comme la liste ; share, s'il est donné, remplace le texte à droite (la part de la personne connectée).
func (s *server) billDays(c wctx, bills []Bill, cats, pms []Label, share func(Bill) string) ([]billDay, error) {
	var days []billDay
	idx, active := map[int64]Member{}, 0
	for _, m := range c.members {
		idx[m.ID] = m
		if m.Activated {
			active++
		}
	}
	icons := map[[2]int64]string{{0, categoryReimburse}: "💰"}
	for kind, labels := range [][]Label{cats, pms} {
		for _, l := range labels {
			if l.Icon != nil {
				icons[[2]int64{int64(kind), l.ID}] = *l.Icon
			}
		}
	}
	pieces, err := s.st.AttachedBills(c.page.P.ID) // une requête pour toute la liste
	if err != nil {
		return nil, err
	}
	now := time.Unix(s.now(), 0)
	for _, b := range bills {
		label := dayLabel(c.page, time.Unix(b.Timestamp, 0), now)
		if n := len(days); n == 0 || days[n-1].Label != label {
			days = append(days, billDay{Label: label})
		}
		row := billRow{ID: b.ID, What: b.What, Amount: b.Amount, Piece: pieces[b.ID]}
		if row.What == "" {
			row.What = c.page.T("(sans libellé)")
		}
		row.Meta, row.Share = describe(c.page, b, idx, active, c.page.Me)
		if share != nil {
			row.Share = share(b)
		}
		row.Icon = icons[[2]int64{0, b.CategoryID}]
		if row.Icon == "" {
			row.Icon = icons[[2]int64{1, b.PaymentModeID}]
		}
		if row.Icon == "" {
			for _, r := range row.What {
				row.Icon = strings.ToUpper(string(r))
				break
			}
		}
		d := &days[len(days)-1]
		d.Rows = append(d.Rows, row)
	}
	return days, nil
}

type boardRow struct {
	ID                int64
	Name, Word, Class string
	Balance           float64
}

type planRow struct {
	From, To         int64
	FromName, ToName string
	Amount           float64
	Raw              string
}

func (s *server) webBalances(w http.ResponseWriter, r *http.Request, c wctx) error {
	bal, members, err := s.balances(c.page.P.ID)
	if err != nil {
		return err
	}
	data := struct {
		page
		HasMembers bool
		Rows       []boardRow
		Plan       []planRow
		Share      string
		Idem       string // de chaque bouton de remboursement : avec les personnes et le montant, il fait la clé anti-doublon
	}{page: c.page, HasMembers: len(members) > 0, Idem: newIdem()}
	data.Title, data.Tab = c.page.T("Soldes")+", "+c.page.P.Name, "soldes"
	if data.State, err = s.st.State(c.page.P.ID); err != nil {
		return err
	}
	var share strings.Builder // le texte du bouton « Partager le bilan », le même que dans l'appli
	share.WriteString(c.page.P.Name + "\n")
	for _, m := range members {
		class := balanceClass(bal[m.ID])
		if !m.Activated && class == "" {
			continue
		}
		share.WriteString(c.page.Tf("%s : %s", m.Name, signed(bal[m.ID])) + "\n")
		row := boardRow{ID: m.ID, Name: m.Name, Class: class, Balance: bal[m.ID]}
		row.Word = c.page.T(map[string]string{"pos": "reçoit", "neg": "doit", "": "à jour"}[class])
		if c.page.Me != nil && m.ID == c.page.Me.ID {
			row.Name += " (" + c.page.T("toi") + ")"
		}
		data.Rows = append(data.Rows, row)
	}
	data.Plan = settlePlan(bal, members)
	if len(data.Plan) > 0 {
		share.WriteString("\n" + c.page.T("Pour équilibrer") + "\n")
	}
	for _, t := range data.Plan {
		share.WriteString(c.page.Tf("%s doit %s à %s", t.FromName, money(t.Amount), t.ToName) + "\n")
	}
	data.Share = strings.TrimSpace(share.String())
	return s.render(w, http.StatusOK, "soldes.html", data)
}

// webBalanceOf montre d'où vient le solde d'une personne : ce qu'elle a payé, sa part, ses remboursements,
// puis les dépenses qui comptent pour elle et leur effet. L'effet d'une dépense est celui que Balances lui donne
// quand elle est seule : la somme des effets est le solde, au calcul flottant près. Les dépenses sont paginées comme la liste.
func (s *server) webBalanceOf(w http.ResponseWriter, r *http.Request, c wctx) error {
	id, _ := strconv.ParseInt(r.PathValue("mid"), 10, 64)
	who, ok := memberByID(c.members, id)
	if !ok {
		s.errorPage(w, c.page, http.StatusNotFound, "Personne introuvable", "Cette personne n’existe pas ou plus.")
		return nil
	}
	zero := int64(0)
	all, err := s.st.Bills(c.page.P.ID, BillFilter{Deleted: &zero, Reverse: true})
	if err != nil {
		return err
	}
	data := struct {
		page
		Name                         string
		Paid, Share, Given, Received float64
		Balance                      float64
		Class                        string
		Days                         []billDay
		Count                        int
		Prev, Next                   string
	}{page: c.page, Name: who.Name}
	// Les lignes sont arrondies au centime en cumulé, de la plus ancienne à la plus récente : leur somme affichée
	// est exactement le solde affiché, et une dépense nouvelle ne change pas les lignes plus anciennes.
	var mine []Bill
	effect := map[int64]float64{}
	var cum float64
	var shown int64
	for i := len(all) - 1; i >= 0; i-- {
		b := all[i]
		if b.PayerID != who.ID && !slices.Contains(b.OwerIDs, who.ID) {
			continue
		}
		eff := Balances(c.members, []Bill{b})[who.ID]
		cum += eff
		cents := balanceCents(cum)
		effect[b.ID], shown = float64(cents-shown)/100, cents
		mine = append(mine, b)
		paid := 0.0
		if b.PayerID == who.ID {
			paid = b.Amount
		}
		if b.CategoryID == categoryReimburse {
			data.Given, data.Received = data.Given+paid, data.Received+paid-eff
		} else {
			data.Paid += paid
		}
	}
	// Le dernier arrondi est celui du solde de /soldes : sommés dans un autre ordre, les flottants s'écartent sur un demi-centime.
	bal, _, err := s.balances(c.page.P.ID)
	if err != nil {
		return err
	}
	if n := len(mine); n > 0 {
		cents := balanceCents(bal[who.ID])
		effect[mine[n-1].ID] += float64(cents-shown) / 100
		shown = cents
	}
	slices.Reverse(mine)
	// La part se déduit du solde : les quatre montants affichés retombent juste sur lui.
	data.Balance = float64(shown) / 100
	data.Paid, data.Given, data.Received = round2(data.Paid), round2(data.Given), round2(data.Received)
	data.Share = round2(data.Paid + data.Given - data.Received - data.Balance)
	data.Count = len(mine)
	pg := pageOf(r)
	over := suiteOverlap(r, pg)
	from := min(pg*pageSize-over, int64(len(mine)))
	to := min(from+pageSize+over, int64(len(mine)))
	link := func(n int64) string {
		return c.page.Base + "/soldes/" + strconv.FormatInt(who.ID, 10) + "?page=" + strconv.FormatInt(n, 10)
	}
	if to < int64(len(mine)) {
		data.Next = link(pg + 1)
	}
	if pg > 0 {
		data.Prev = link(pg - 1)
	}
	cats, err := s.st.Labels(c.page.P.ID, "categories", "a")
	if err != nil {
		return err
	}
	pms, err := s.st.Labels(c.page.P.ID, "payment_modes", "a")
	if err != nil {
		return err
	}
	if data.Days, err = s.billDays(c, mine[from:to], cats, pms, func(b Bill) string { return signed(effect[b.ID]) }); err != nil {
		return err
	}
	data.Class = balanceClass(data.Balance)
	data.Title, data.Tab = who.Name+", "+c.page.P.Name, "soldes"
	if data.State, err = s.st.State(c.page.P.ID); err != nil {
		return err
	}
	return s.render(w, http.StatusOK, "solde.html", data)
}

// typed écrit un montant comme on le tape dans le formulaire : « 12,5 ».
func typed(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', -1, 64), ".", ",", 1)
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// settlePlan : les remboursements proposés, arrondis au centime.
func settlePlan(bal map[int64]float64, members []Member) []planRow {
	idx, order := map[int64]Member{}, make([]int64, 0, len(members))
	for _, m := range members {
		idx[m.ID] = m
		order = append(order, m.ID)
	}
	var plan []planRow
	for _, t := range Settle(bal, order) {
		amount := roundBalance(t.Amount)
		if amount < 0.01 {
			continue // bruit de calcul : personne ne rembourse moins d'un centime
		}
		plan = append(plan, planRow{From: t.From, To: t.To, FromName: idx[t.From].Name, ToName: idx[t.To].Name,
			Amount: amount, Raw: strconv.FormatFloat(amount, 'f', 2, 64)})
	}
	return plan
}

func memberByID(members []Member, id int64) (Member, bool) {
	for _, m := range members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

// webFull répond à l'invité que le projet est plein (guestFull), et rend vrai s'il l'a fait.
func (s *server) webFull(w http.ResponseWriter, c wctx) (bool, error) {
	if !c.page.Guest {
		return false, nil
	}
	full, err := s.guestFull(c.page.P.ID)
	if full && err == nil {
		s.errorPage(w, c.page, http.StatusForbidden, "Projet plein", "Ce projet a trop de dépenses pour en ajouter par un lien d’invité.")
	}
	return full, err
}

func (s *server) webReimburse(w http.ResponseWriter, r *http.Request, c wctx) error {
	fromID, _ := strconv.ParseInt(r.PostFormValue("from"), 10, 64)
	toID, _ := strconv.ParseInt(r.PostFormValue("to"), 10, 64)
	from, ok1 := memberByID(c.members, fromID)
	to, ok2 := memberByID(c.members, toID)
	amount, ok3 := parseAmount(r.PostFormValue("amount"))
	amount = math.Round(amount*100) / 100 // avant le contrôle : 0,004 ne doit pas donner un remboursement de zéro
	if !ok1 || !ok2 || !ok3 || amount <= 0 || fromID == toID {
		s.errorPage(w, c.page, http.StatusBadRequest, "Remboursement refusé", "Ce remboursement n’est pas valide. Reviens aux soldes et réessaie.")
		return nil
	}
	if stop, err := s.webFull(w, c); stop || err != nil {
		return err
	}
	now := s.now()
	b := Bill{ProjectID: c.page.P.ID, What: from.Name + " → " + to.Name, Amount: amount, Timestamp: now,
		PayerID: from.ID, CategoryID: categoryReimburse, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: now}
	// Double appui, page rechargée, réponse perdue : le même bouton ne rembourse qu'une fois.
	idem := newIdem()
	if v := r.PostFormValue("idem"); validIdem(v) {
		idem = idemKey(c.page.P.ID, c.uid, r.PostForm)
	}
	if fresh, err := s.st.SaveBillsOnce([]*Bill{&b}, [][]int64{{to.ID}}, idem, nil); err != nil {
		return err
	} else if fresh {
		s.record(c.page.P, c.actor, "settle", billLine(b), b.ID, true)
	}
	return done(w, r, c.page.Base+"/soldes", "settled")
}

type option struct{ Value, Label string }

var repeats = []option{{"n", "Jamais"}, {"d", "Chaque jour"}, {"w", "Chaque semaine"}, {"b", "Toutes les deux semaines"},
	{"s", "Le 1er et le 15 du mois"}, {"m", "Chaque mois"}, {"y", "Chaque année"}}

type billForm struct {
	page
	Bill                               *Bill // nil : création
	Action                             string
	Amount, What, Date, Comment        string
	Split, Repeat, Until               string
	Every                              string // « tous les N » ; ne compte que pour « d », « w », « m » et « y » (recur.go)
	PayerID, CategoryID, PaymentModeID int64
	Owers                              map[int64]bool
	Seen                               string // la version que le formulaire montre : last_changed de la dépense
	Stale                              string // la dépense a changé depuis l'ouverture du formulaire
	Parts                              map[int64]string
	Articles                           []articleRow // répartition « Par articles » : les lignes du ticket
	ArticleBad                         int          // numéro de la première ligne en erreur : son prix reçoit le focus
	ArticlesSent                       bool         // lignes relues d'un envoi : sinon tout le monde est coché d'avance
	Ocr                                bool         // le serveur porte de quoi lire la photo d'un ticket dans le navigateur
	Members                            []Member
	Categories, PaymentModes           []Label
	Repeats                            []option
	MoveTargets                        []option // projets où la dépense peut être déplacée : Value l'identifiant, Label le nom
	Errors                             map[string]string
	Focus                              string // premier champ en erreur : il reçoit autofocus
	Idem                               string // identifiant de saisie (champ caché) : rejoué, il ne crée pas la dépense deux fois
	Posted                             bool   // formulaire rendu de nouveau après un envoi refusé : l'identifiant envoyé est gardé
	Hints                              string // création : JSON de paires [libellé, catégorie], la plus récente d'abord
	Phrase, Guessed                    string // phrase lue (phrase.go) ; catégorie qu'elle a reprise de la dernière fois
	Filled, DateSaid                   bool   // formulaire rempli depuis une phrase, à relire ; elle donnait la date
	Piece                              *Attachment
	PieceSize, PieceError              string // taille lisible ; refus du dernier envoi de pièce
	FileAgain                          bool   // saisie refusée avec un fichier joint : le navigateur ne le garde pas, il faut le rechoisir
	History                            []historyRow
	HistoryBorn                        bool // la première ligne de l'historique est la naissance de la dépense
}

// articleRow est une ligne de la répartition « Par articles » : un article, son prix, qui le prend.
// shortcut: un nombre fixe de lignes, pour un formulaire sans script ; à rendre extensible si un ticket en demande plus.
type articleRow struct {
	N            int
	Label, Price string
	Takers       map[int64]bool
}

const articleRows = 10

// newBillForm prépare le formulaire : membres actifs (plus ceux de la dépense), catégories, moyens de paiement.
func (s *server) newBillForm(c wctx, b *Bill) (*billForm, error) {
	pid := c.page.P.ID
	f := &billForm{page: c.page, Bill: b, Action: c.page.Base + "/ajouter", Split: "parts", Repeat: "n",
		Owers: map[int64]bool{}, Parts: map[int64]string{}, Repeats: make([]option, len(repeats)), Errors: map[string]string{}}
	f.Title, f.Tab, f.Sub, f.Idem = f.T("Nouvelle dépense"), "depenses", true, newIdem()
	for i := 0; i < articleRows; i++ {
		f.Articles = append(f.Articles, articleRow{N: i + 1, Takers: map[int64]bool{}})
	}
	for i, o := range repeats {
		f.Repeats[i] = option{o.Value, f.T(o.Label)}
	}
	var err error
	if b == nil {
		if f.Hints, err = s.st.Hints(pid); err != nil {
			log.Printf("catégories devinées : %v", err) // un confort : le formulaire s'affiche sans
		}
	}
	if f.Categories, err = s.st.Labels(pid, "categories", c.page.P.CategorySort); err != nil {
		return nil, err
	}
	if f.PaymentModes, err = s.st.Labels(pid, "payment_modes", c.page.P.PaymentModeSort); err != nil {
		return nil, err
	}
	f.Categories = append(f.Categories, Label{ID: categoryReimburse, Name: sp(f.T("Remboursement"))})
	inBill := map[int64]bool{}
	if b != nil {
		f.Seen = strconv.FormatInt(b.LastChanged, 10)
		keep := func(list []Label, id int64, name string) []Label {
			for _, l := range list {
				if l.ID == id || id == 0 {
					return list
				}
			}
			return append(list, Label{ID: id, Name: sp(name)})
		}
		f.Categories = keep(f.Categories, b.CategoryID, f.T("Catégorie d’origine"))
		f.PaymentModes = keep(f.PaymentModes, b.PaymentModeID, f.T("Moyen d’origine"))
		inBill[b.PayerID] = true
		for _, id := range b.OwerIDs {
			inBill[id] = true
		}
	}
	for _, m := range c.members {
		if m.Activated || inBill[m.ID] {
			f.Members = append(f.Members, m)
		}
	}
	if b != nil && c.uid != "" && c.page.Level >= levelParticipant && !c.page.P.DeletionDisabled {
		if f.MoveTargets, err = s.moveTargets(c.uid, pid); err != nil {
			return nil, err
		}
	}
	if b != nil {
		if f.History, f.HistoryBorn, err = s.billHistory(c, b.ID); err != nil {
			return nil, err
		}
	}
	return f, nil
}

func (s *server) loadBill(w http.ResponseWriter, r *http.Request, c wctx) (*Bill, error) {
	if r.PathValue("bid") == "" {
		return nil, nil
	}
	b, err := s.st.Bill(c.page.P.ID, pathID(r, "bid"))
	if err == nil && b.Deleted != 0 {
		err = errNotFound
	}
	if errors.Is(err, errNotFound) {
		s.errorPage(w, c.page, http.StatusNotFound, "Dépense introuvable", "Cette dépense n’existe pas ou plus.")
		return nil, errNotFound
	}
	return &b, err
}

func (s *server) webBillForm(w http.ResponseWriter, r *http.Request, c wctx) error {
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.billFormPage(w, r, c, b, http.StatusOK, "")
}

// billFormPage rend la page d'une dépense (nil : saisie d'une nouvelle) ; pieceErr : le refus d'un envoi de pièce, affiché près de son champ.
// ticketReader propose la lecture de ticket sur une nouvelle dépense, seule à porter la saisie par articles,
// et élargit la politique de sécurité de cette page-là.
func (s *server) ticketReader(w http.ResponseWriter, f *billForm) {
	if f.Ocr = s.ocrDir != "" && f.Bill == nil; f.Ocr {
		w.Header().Set("Content-Security-Policy", ocrCSP)
	}
}

// blankBill : une dépense neuve est du jour, payée par la personne connectée, pour tout le monde.
func (s *server) blankBill(f *billForm) {
	f.Date = time.Unix(s.now(), 0).Format("2006-01-02")
	if f.Me != nil {
		f.PayerID = f.Me.ID
	}
	for _, m := range f.Members {
		f.Owers[m.ID] = true
	}
}

func (s *server) billFormPage(w http.ResponseWriter, r *http.Request, c wctx, b *Bill, status int, pieceErr string) error {
	f, err := s.newBillForm(c, b)
	if err != nil {
		return err
	}
	if b == nil {
		s.blankBill(f)
		// ?de=<dépense> : duplication, la date du jour et pas de répétition ; la répartition suit les parts de chacun, comme toute dépense enregistrée.
		if de, err := strconv.ParseInt(r.URL.Query().Get("de"), 10, 64); err == nil {
			if src, err := s.st.Bill(c.page.P.ID, de); err == nil && src.Deleted == 0 {
				f.Amount = typed(src.Amount)
				f.What, f.PayerID, f.CategoryID, f.PaymentModeID = src.What, src.PayerID, src.CategoryID, src.PaymentModeID
				f.Owers = map[int64]bool{}
				for _, id := range src.OwerIDs {
					f.Owers[id] = true
				}
			}
		}
	} else {
		f.Title, f.Action = f.T("Modifier la dépense"), c.page.Base+"/d/"+strconv.FormatInt(b.ID, 10)
		f.Amount = typed(b.Amount)
		f.What, f.Comment, f.Repeat, f.Every = b.What, b.Comment, b.Repeat, strconv.FormatInt(max(b.RepeatFreq, 1), 10)
		if b.RepeatUntil != nil {
			f.Until = *b.RepeatUntil
		}
		f.Date = time.Unix(b.Timestamp, 0).Format("2006-01-02")
		f.PayerID, f.CategoryID, f.PaymentModeID = b.PayerID, b.CategoryID, b.PaymentModeID
		for _, id := range b.OwerIDs {
			f.Owers[id] = true
		}
		if f.Piece, err = s.st.Attachment(c.page.P.ID, b.ID); err != nil {
			return err
		}
		if f.Piece != nil {
			f.PieceSize = humanSize(c.page, f.Piece.Size)
		}
		f.PieceError = pieceErr
	}
	s.ticketReader(w, f)
	return s.render(w, status, "depense.html", f)
}

func (s *server) badForm(w http.ResponseWriter, c wctx) error {
	s.errorPage(w, c.page, http.StatusBadRequest, "Formulaire illisible", "Le formulaire envoyé est trop gros ou abîmé.")
	return nil
}

func (s *server) webSaveBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	if r.PathValue("bid") != "" {
		if err := r.ParseForm(); err != nil {
			return s.badForm(w, c)
		}
		defer s.lockBills(r)()
	}
	old, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := s.newBillForm(c, old)
	if err != nil {
		return err
	}
	if old == nil && isMultipart(r) { // saisie avec pièce jointe : le fichier tient en mémoire, deux envois à la fois au plus
		if r.ContentLength < 0 || r.ContentLength > 1<<20 {
			release, ok := uploadSlot(w, r)
			if !ok {
				return nil
			}
			defer release()
		}
		err = r.ParseMultipartForm(pieceMax + pieceSlack)
	} else {
		err = r.ParseForm()
	}
	if err != nil {
		return s.badForm(w, c)
	}
	pid, form, now := c.page.P.ID, r.PostForm, s.now()
	// La file d'un appareil dit qui a saisi la dépense : elle ne part jamais sous la session d'une autre personne.
	if as := form.Get("as"); as != "" && as != c.uid {
		s.errorPage(w, c.page, http.StatusConflict, "Autre personne", "Cette dépense a été saisie par une autre personne sur cet appareil : elle n’a pas été enregistrée.")
		return nil
	}
	idem := ""
	if old == nil && validIdem(form.Get("idem")) {
		f.Idem, f.Posted = form.Get("idem"), true
		idem = idemKey(pid, c.uid, form)
		// Réponse perdue en route : la dépense existe déjà, on répond comme à la première fois.
		if seen, err := s.st.IdemSeen(idem); err != nil {
			return err
		} else if seen {
			return done(w, r, c.page.Base, "added")
		}
	}
	if old == nil {
		if stop, err := s.webFull(w, c); stop || err != nil {
			return err
		}
	}
	var data []byte // la pièce jointe d'une nouvelle dépense, s'il y en a une
	var filename string
	if old == nil && r.MultipartForm != nil {
		if fhs := r.MultipartForm.File["file"]; len(fhs) > 0 && fhs[0].Size > 0 {
			filename = fhs[0].Filename
			if fhs[0].Size > pieceMax {
				f.Errors["file"] = f.T("Ce fichier dépasse la taille permise (10 Mo).")
			} else if fl, err := fhs[0].Open(); err != nil {
				f.Errors["file"] = f.T("Aucun fichier reçu.")
			} else {
				data, err = io.ReadAll(fl)
				fl.Close()
				if err != nil {
					f.Errors["file"] = f.T("Aucun fichier reçu.")
				}
			}
		}
	}
	f.Amount, f.What, f.Date = strings.TrimSpace(form.Get("amount")), strings.TrimSpace(form.Get("what")), form.Get("date")
	f.Comment, f.Repeat, f.Until = strings.TrimSpace(form.Get("comment")), form.Get("repeat"), form.Get("until")
	if _, err := time.Parse("2006-01-02", f.Until); err != nil {
		f.Until = ""
	}
	f.PayerID, _ = strconv.ParseInt(form.Get("payer"), 10, 64)
	f.CategoryID, _ = strconv.ParseInt(form.Get("cat"), 10, 64)
	f.PaymentModeID, _ = strconv.ParseInt(form.Get("pm"), 10, 64)
	// Supprimés pendant la saisie : la dépense s'enregistre sans, plutôt qu'avec un numéro qui ne mène à rien.
	if !slices.ContainsFunc(f.Categories, func(l Label) bool { return l.ID == f.CategoryID }) {
		f.CategoryID = 0
	}
	if !slices.ContainsFunc(f.PaymentModes, func(l Label) bool { return l.ID == f.PaymentModeID }) {
		f.PaymentModeID = 0
	}
	if old != nil {
		f.Title, f.Action = f.T("Modifier la dépense"), c.page.Base+"/d/"+strconv.FormatInt(old.ID, 10)
	} else if v := form.Get("split"); v == "montants" || v == "perso" || v == "pct" || v == "articles" {
		f.Split = v
	}

	allowed := map[int64]bool{}
	for _, m := range f.Members {
		allowed[m.ID] = true
	}
	var owers []int64
	for _, v := range form["for"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && allowed[id] && !f.Owers[id] {
			f.Owers[id] = true
			owers = append(owers, id)
		}
	}
	// Quelqu'un sorti du partage pendant la saisie, ou avant l'envoi d'une dépense gardée hors ligne : l'oublier sans le
	// dire ferait payer sa part aux autres.
	for k, vs := range form {
		who, isPart := strings.CutPrefix(k, "part-")
		row, isTaker := strings.CutPrefix(k, "artm-")
		// Seulement ce que cette répartition lit : les cases cochées d'office ailleurs ne sont pas un choix.
		switch {
		case k == "for" && (f.Split == "parts" || f.Split == "perso"):
		case isPart && f.Split != "parts" && f.Split != "articles" && strings.TrimSpace(form.Get(k)) != "":
			vs = []string{who}
		case isTaker && f.Split == "articles" && strings.TrimSpace(form.Get("art-"+row)+form.Get("artp-"+row)) != "":
		default:
			continue
		}
		for _, v := range vs {
			if id, err := strconv.ParseInt(v, 10, 64); err == nil && !allowed[id] {
				f.Errors["for"] = f.T("Une personne que tu avais choisie n’est plus dans le partage : vérifie pour qui est la dépense.")
			}
		}
	}
	amount, okAmount := parseExpr(f.Amount)
	amount = math.Round(amount*100) / 100
	if old != nil && f.Amount == typed(old.Amount) {
		// Pas touché : gardé tel quel, même négatif ou plus fin que le centime (import, MoneyBuster), comme dans l'API.
		amount, okAmount = old.Amount, true
	} else if !okAmount || amount <= 0 {
		okAmount = false
		f.Errors["amount"] = f.T("Écris un montant plus grand que zéro, par exemple 12,50, ou un calcul : 12,50+8.")
	} else {
		f.Amount = typed(amount) // le calcul est réaffiché résolu
	}
	if f.What == "" {
		f.Errors["what"] = f.T("Écris ce que c’est : « courses », « essence »…")
	} else if len([]rune(f.What)) > 300 {
		f.Errors["what"] = f.T("Ce libellé est trop long (300 caractères au plus).")
	}
	if len([]rune(f.Comment)) > 1000 {
		f.Errors["comment"] = f.T("Ce commentaire est trop long (1 000 caractères au plus).")
	}
	if !allowed[f.PayerID] {
		f.Errors["payer"] = f.T("Choisis qui a payé.")
	}
	if len(f.Repeat) != 1 || !strings.Contains(frequencies, f.Repeat) {
		f.Repeat = "n"
	}
	every := int64(1)
	if old != nil {
		every = old.RepeatFreq
	}
	// Champ absent (formulaire ouvert avant la mise à jour) ou rythme qui ignore le pas : il ne change pas.
	if form.Has("every") && strings.Contains("dwmy", f.Repeat) {
		f.Every = strings.TrimSpace(form.Get("every"))
		n, err := strconv.ParseInt(f.Every, 10, 64)
		if err != nil || n < 1 || n > 1000 {
			f.Errors["every"] = f.T("Indique un nombre entier de 1 à 1000.")
		}
		every = n
	}
	day, err := time.ParseInLocation("2006-01-02", f.Date, time.Local)
	if err != nil {
		f.Errors["date"] = f.T("Cette date n’est pas lisible.")
	} else if !okTimestamp(day.Unix()) { // « 0026 » pour 2026
		f.Errors["date"] = f.T("L’année doit être comprise entre 1970 et 2099.")
	}

	// Parts saisies par personne, pour les répartitions « montants », « perso » et « pourcentages ».
	parts, sum := map[int64]float64{}, 0.0
	for _, m := range f.Members {
		raw := strings.TrimSpace(form.Get("part-" + strconv.FormatInt(m.ID, 10)))
		f.Parts[m.ID] = raw
		// Des montants saisis sans changer la répartition : enregistrer à parts égales serait faux sans le dire.
		if raw != "" && f.Split == "parts" {
			f.Errors["parts"] = f.T("Tu as saisi des montants par personne : choisis aussi la répartition, par exemple « Montants à la main », ou efface-les.")
		}
		if raw == "" || f.Split == "parts" || f.Split == "articles" {
			continue
		}
		v, ok := parseAmount(raw)
		if !ok || v < 0 {
			if f.Split == "pct" {
				f.Errors["parts"] = f.Tf("Le pourcentage de %s n’est pas lisible.", m.Name)
			} else {
				f.Errors["parts"] = f.Tf("Le montant de %s n’est pas lisible.", m.Name)
			}
			continue
		}
		if f.Split != "pct" {
			v = math.Round(v*100) / 100 // une part est un montant : au centime, sinon la somme des dépenses s'écarte du total saisi
		}
		parts[m.ID] = v
		sum += v
	}
	// « Par articles » : chaque article se partage à parts égales entre ses preneurs, au centime (le reste aux
	// premiers de la liste), puis s'enregistre comme « montants à la main ». Le montant saisi doit être le total.
	details := map[int64][]string{}
	if f.Split == "articles" {
		f.ArticlesSent = true
		cents, total, priced := map[int64]int64{}, int64(0), false
		for i := range f.Articles {
			row, n := &f.Articles[i], strconv.Itoa(i+1)
			row.Label, row.Price = strings.TrimSpace(form.Get("art-"+n)), strings.TrimSpace(form.Get("artp-"+n))
			for _, v := range form["artm-"+n] {
				if id, err := strconv.ParseInt(v, 10, 64); err == nil && allowed[id] {
					row.Takers[id] = true
				}
			}
			if row.Price == "" && row.Label == "" {
				continue
			}
			// La première ligne fautive est celle qu'on signale.
			bad := func(format string) {
				if f.Errors["parts"] == "" {
					f.Errors["parts"], f.ArticleBad = f.Tf(format, i+1), i+1
				}
			}
			v, ok := parseExpr(row.Price)
			c, takers := int64(math.Round(v*100)), int64(len(row.Takers))
			if !ok || c <= 0 {
				bad("Le prix de l’article %d n’est pas lisible.")
				continue
			}
			if takers == 0 {
				bad("Coche qui prend l’article %d.")
				continue
			}
			priced, total = true, total+c
			k := int64(0)
			for _, m := range f.Members {
				if !row.Takers[m.ID] {
					continue
				}
				share := c / takers
				if k < c%takers {
					share++
				}
				k++
				cents[m.ID] += share
				if row.Label != "" && share > 0 {
					details[m.ID] = append(details[m.ID], row.Label+" "+strings.TrimSuffix(money(float64(share)/100), "\u00a0€"))
				}
			}
		}
		if !priced && f.Errors["parts"] == "" {
			f.Errors["parts"] = f.T("Écris au moins un article avec son prix.")
		}
		for id, c := range cents {
			parts[id] = float64(c) / 100
		}
		sum = float64(total) / 100
	}
	// « Pourcentages » et « Par articles » s'enregistrent comme « montants à la main » : une dépense simple par personne.
	split := f.Split
	if split == "articles" {
		split = "montants"
	}
	if split == "pct" {
		split = "montants"
		if f.Errors["parts"] == "" && math.Abs(sum-100) > pctTolerance {
			f.Errors["parts"] = f.Tf("Les pourcentages font %s %%, pas 100 %%.", strings.Replace(strconv.FormatFloat(math.Round(sum*100)/100, 'f', -1, 64), ".", ",", 1))
		} else if f.Errors["parts"] == "" && okAmount {
			parts, sum = pctToAmounts(f.Members, parts, amount), amount
		}
	}
	rest := amount - sum
	switch {
	case f.Errors["parts"] != "" || !okAmount:
	case f.Split == "articles" && math.Abs(rest) >= cent:
		f.Errors["parts"] = f.Tf("Les articles font %s, pas %s.", money(sum), money(amount))
	case split == "montants" && math.Abs(rest) >= cent:
		f.Errors["parts"] = f.Tf("Les montants par personne font %s, pas %s.", money(sum), money(amount))
	case split == "perso" && rest <= -cent:
		f.Errors["parts"] = f.Tf("Les parts perso font %s, plus que le montant.", money(sum))
	}
	if split != "montants" && len(owers) == 0 && (split == "parts" || rest >= cent) {
		f.Errors["for"] = f.T("Coche au moins une personne.")
	}
	if len(f.Errors) > 0 {
		f.FileAgain = data != nil
		if v, err := strconv.ParseInt(form.Get("vu"), 10, 64); err == nil && old != nil { // une saisie à corriger n'a pas montré la version récente
			f.Seen = strconv.FormatInt(v, 10)
		}
		for _, k := range []string{"amount", "what", "payer", "for", "date", "parts", "every", "comment", "file"} {
			if f.Errors[k] != "" {
				f.Focus = k
				break
			}
		}
		s.ticketReader(w, f)
		return s.render(w, http.StatusUnprocessableEntity, "depense.html", f)
	}

	// Midi : la date reste la même quel que soit le fuseau du client qui la relira.
	ts := day.Add(12 * time.Hour).Unix()
	if day.Format("2006-01-02") == time.Unix(now, 0).Format("2006-01-02") {
		ts = now
	}
	b := Bill{ProjectID: pid, Repeat: f.Repeat}
	if old != nil {
		b = *old
		b.Repeat = f.Repeat
		if time.Unix(old.Timestamp, 0).Format("2006-01-02") == f.Date {
			ts = old.Timestamp
		}
	}
	b.RepeatFreq, b.RepeatUntil = every, nil
	if f.Until != "" && f.Repeat != "n" {
		b.RepeatUntil = &f.Until
	}
	b.What, b.Comment, b.Timestamp, b.PayerID, b.CategoryID, b.LastChanged = f.What, f.Comment, ts, f.PayerID, f.CategoryID, now
	if old == nil || old.PaymentModeID != f.PaymentModeID {
		b.PaymentModeID, b.PaymentMode = f.PaymentModeID, "n"
	}
	for _, m := range f.PaymentModes {
		if m.ID == f.PaymentModeID && m.OldID != nil && *m.OldID != "" {
			b.PaymentMode = *m.OldID
		}
	}
	var bills []*Bill
	var billOwers [][]int64
	add := func(amount float64, owers []int64, suffix string) {
		nb := b
		nb.Amount, nb.What = amount, b.What+suffix
		bills, billOwers = append(bills, &nb), append(billOwers, owers)
	}
	if split != "parts" {
		for _, m := range f.Members {
			if v := parts[m.ID]; v >= cent {
				add(v, []int64{m.ID}, " ("+m.Name+")")
				// Les articles nommés de la personne, à la suite du commentaire, dans la limite de sa taille.
				if d := details[m.ID]; len(d) > 0 {
					// Un détail qui ne tient pas en entier n'est pas écrit : coupé, il mentirait.
					if c := strings.TrimSpace(b.Comment + "\n" + strings.Join(d, ", ")); len([]rune(c)) <= 1000 {
						bills[len(bills)-1].Comment = c
					}
				}
			}
		}
	}
	if split == "parts" {
		add(amount, owers, "")
	} else if split == "perso" && rest >= cent {
		add(round2(rest), owers, "") // la différence de deux flottants n’est pas au centime
	}
	// Le formulaire montrait une version plus ancienne : l'enregistrer effacerait sans le dire ce qui a changé depuis.
	// Déjà enregistrée telle quelle (double appui, réponse perdue) : rien à dire.
	if seen := form.Get("vu"); old != nil && seen != "" && seen != strconv.FormatInt(old.LastChanged, 10) {
		if sameBill(*old, *bills[0], owers) {
			return done(w, r, c.page.Base, "edited")
		}
		f.Stale = f.Tf("Cette dépense a changé pendant que tu l’avais ouverte : elle vaut maintenant %s, « %s ». Enregistre de nouveau pour la remplacer par ta version, ci-dessous.", money(old.Amount), old.What)
		if old.Repeat == "n" && f.Repeat != "n" {
			handed, err := s.st.RepeatHanded(pid, old.ID)
			if err != nil {
				return err
			}
			if handed == f.Repeat { // la répétition est passée à la dépense suivante : la garder ici ferait deux séries
				f.Repeat = "n"
			}
		}
		return s.render(w, http.StatusConflict, "depense.html", f)
	}
	// Une saisie découpée garde son total sur chaque dépense : ressaisir le ticket entier prévient aussi (#64).
	if old == nil && len(bills) > 1 {
		for _, nb := range bills {
			nb.TicketTotal = amount
		}
	}
	// Une pièce refusée (type, place) ne crée rien et ne réserve pas la clé : la saisie revient avec l'erreur. Une copie par dépense.
	if data != nil {
		if status, msg, err := s.checkPiece(pid, 0, data, len(bills)); err != nil {
			return err
		} else if status != 0 {
			f.Errors["file"], f.Focus, f.FileAgain = f.T(msg), "file", true
			s.ticketReader(w, f)
			return s.render(w, status, "depense.html", f)
		}
	}
	action, lost := "edit", false
	if old != nil {
		if err := s.st.SaveBills(bills, billOwers); err != nil {
			return err
		}
	} else {
		action = "add"
		if idem == "" { // identifiant absent ou illisible : rien ne protège d'un renvoi, comme avant
			idem = newIdem()
		}
		var pieces []*Attachment
		var files []string
		for range bills {
			if data == nil {
				break
			}
			a, err := s.filePiece(pid, data, filename)
			if err != nil { // disque plein : la dépense s'enregistre quand même, et la personne est avertie
				log.Printf("pièce d'une nouvelle dépense de %s non enregistrée : %v", pid, err)
				s.st.removePieces(files)
				pieces, files, lost = nil, nil, true
				break
			}
			pieces, files = append(pieces, a), append(files, a.File)
		}
		// Après les contrôles : un envoi refusé ne réserve rien, la version corrigée pourra partir.
		if fresh, err := s.st.SaveBillsOnce(bills, billOwers, idem, pieces); err != nil || !fresh {
			s.st.removePieces(files)
			if err != nil {
				return err
			}
			return done(w, r, c.page.Base, "added")
		}
	}
	for _, nb := range bills {
		s.record(c.page.P, c.actor, action, billLine(*nb), nb.ID, true)
		s.checkBudget(c.page.P, *nb)
		if data != nil && !lost {
			s.record(c.page.P, c.actor, "attach", billLine(*nb), nb.ID, false)
		}
	}
	if old != nil {
		return done(w, r, c.page.Base, "edited")
	}
	if lost {
		return done(w, r, c.page.Base, "added-nopiece")
	}
	return done(w, r, c.page.Base, "added")
}

// sameBill : les deux dépenses disent la même chose, dates d'enregistrement à part.
func sameBill(a, b Bill, owers []int64) bool {
	until := func(b Bill) string {
		if b.RepeatUntil == nil || b.Repeat == "n" {
			return ""
		}
		return *b.RepeatUntil
	}
	was, now := slices.Sorted(slices.Values(a.OwerIDs)), slices.Sorted(slices.Values(owers))
	return a.What == b.What && a.Comment == b.Comment && a.Amount == b.Amount && a.Timestamp == b.Timestamp && a.PayerID == b.PayerID &&
		a.CategoryID == b.CategoryID && a.PaymentModeID == b.PaymentModeID && a.Repeat == b.Repeat &&
		(a.Repeat == "n" || a.RepeatFreq == b.RepeatFreq) && until(a) == until(b) && slices.Equal(was, now)
}

func (s *server) webDeleteBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	if c.page.P.DeletionDisabled {
		s.errorPage(w, c.page, http.StatusForbidden, "Suppression désactivée", "Ce projet n’autorise pas la suppression des dépenses.")
		return nil
	}
	defer s.lockBills(r)()
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	b.Deleted, b.LastChanged = 1, s.now()
	if err := s.st.SaveBill(b, nil); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "trash", billLine(*b), b.ID, true)
	return done(w, r, c.page.Base, "trashed")
}

type linkRow struct {
	Link
	URL, Member string
	Open        bool         // déplié : le lien qu'on vient de créer
	MB          template.URL // lien cospend:// ; vide sans adresse publique
}

// settingsTitles : les pages des réglages ; "" est le menu.
var settingsTitles = map[string]string{"": "Réglages", "personnes": "Personnes", "acces": "Accès au projet", "listes": "Catégories et moyens de paiement",
	"plafonds": "Plafonds du mois", "notifications": "Notifications", "projet": "Nom, export et archivage"}

func (s *server) settingsPage(w http.ResponseWriter, c wctx, section string, status int, errMsg string) error {
	data := struct {
		page
		Members   []Member
		Error     string
		Owner     string
		Shares    []Share
		Users     []string
		Links     []linkRow
		Ntfy      bool
		Remind    string
		NtfyReady bool
		Levels    []option
		Budgets   []budgetRow
		Lists     []labelList
		Section   string
		Heading   string
		At        string // le formulaire refusé ; vide : l'erreur est en tête de page
		People    []personRow
		Menu      menuStates
		AtParts   bool
	}{page: c.page, Members: c.members, Error: errMsg, NtfyReady: s.ntfyURL != "", Section: section, Heading: c.page.T(settingsTitles[section]), At: c.at, AtParts: c.atParts}
	data.Title, data.Tab, data.Sub = data.Heading+", "+c.page.P.Name, "reglages", section != ""
	for _, m := range c.members {
		data.People = append(data.People, personRow{m, c.page.personState(m)})
	}
	pid := c.page.P.ID
	var err error
	if data.Ntfy, err = s.st.ProjectNtfy(pid); err != nil {
		return err
	}
	if data.Remind, err = s.st.ProjectRemind(pid); err != nil {
		return err
	}
	if c.page.Level >= levelMaintainer {
		for _, l := range []labelList{{Seg: "categories", Title: "Catégories", New: "Nouvelle catégorie", Note: "Supprimer une catégorie remet ses dépenses à « Aucune » et retire son plafond."},
			{Seg: "moyens", Title: "Moyens de paiement", New: "Nouveau moyen de paiement", Note: "Supprimer un moyen de paiement le retire de ses dépenses."}} {
			labels, err := s.st.Labels(pid, labelSegments[l.Seg], "m")
			if err != nil {
				return err
			}
			for _, x := range labels {
				row := labelRow{ID: x.ID}
				if x.Name != nil {
					row.Name = *x.Name
				}
				if x.Icon != nil {
					row.Icon = *x.Icon
				}
				l.Rows = append(l.Rows, row)
			}
			data.Lists = append(data.Lists, l)
		}
	}
	if c.page.Level >= levelAdmin {
		for _, l := range []option{{"1", "Lecture"}, {"2", "Saisie"}, {"3", "Saisie et personnes"}, {"4", "Tout, partages compris"}} {
			data.Levels = append(data.Levels, option{l.Value, c.page.T(l.Label)})
		}
		if c.page.P.UserID != nil {
			data.Owner = *c.page.P.UserID
		}
		shares, err := s.st.Shares(pid)
		if err != nil {
			return err
		}
		shared := map[string]bool{data.Owner: true}
		for _, sh := range shares {
			if sh.Type == "u" {
				data.Shares = append(data.Shares, sh)
				shared[sh.UserID] = true
			}
		}
		users, err := s.st.Users()
		if err != nil {
			return err
		}
		for _, u := range users {
			if !shared[u] {
				data.Users = append(data.Users, u)
			}
		}
		if data.Budgets = c.budgets; data.Budgets == nil {
			if data.Budgets, err = s.budgetRows(pid); err != nil {
				return err
			}
		}
		links, err := s.st.Links(pid)
		if err != nil {
			return err
		}
		for _, l := range links {
			row := linkRow{Link: l, URL: s.publicURL + "/i/" + url.PathEscape(l.Token)}
			if !l.HasPw {
				row.MB = template.URL(s.mbLink(l.Token))
			}
			if l.MemberID != nil {
				if m, ok := memberByID(c.members, *l.MemberID); ok {
					row.Member = m.Name
				}
			}
			data.Links = append(data.Links, row)
		}
		// Le lien qu'on vient de créer est le dernier : déplié, sinon rien à l'écran ne dit où il est.
		if n := len(data.Links); n > 0 && c.page.Notice == c.page.T(notices["link-added"]) {
			data.Links[n-1].Open = true
		}
	}
	if section == "" {
		accounts, links := len(data.Shares)+1, len(data.Links)
		if data.Menu, err = s.menuStates(c); err != nil {
			return err
		}
		data.Menu.Access = c.page.count(accounts, "1 compte", "%d comptes") + ", " + c.page.count(links, "1 lien d’invité", "%d liens d’invité")
		var capped []string
		for _, b := range data.Budgets {
			if b.Value != "" {
				capped = append(capped, b.Name)
			}
		}
		if data.Menu.Budgets = strings.Join(capped, ", "); len(capped) == 0 {
			data.Menu.Budgets = c.page.T("Aucun plafond")
		}
		switch {
		case !data.NtfyReady:
			data.Menu.Ntfy = c.page.T("ntfy n’est pas configuré sur ce serveur.")
		case !data.Ntfy:
			data.Menu.Ntfy = c.page.T("Désactivées")
		case data.Remind == "w":
			data.Menu.Ntfy = c.page.T("À chaque dépense, rappel chaque semaine")
		case data.Remind == "m":
			data.Menu.Ntfy = c.page.T("À chaque dépense, rappel chaque mois")
		default:
			data.Menu.Ntfy = c.page.T("À chaque dépense")
		}
	}
	return s.render(w, status, "reglages.html", data)
}

type personRow struct {
	Member
	State string
}

func (p page) personState(m Member) string {
	state := p.T("1 part")
	if m.Weight != 1 {
		state = p.Tf("%v parts", m.Weight)
	}
	if !m.Activated {
		state += ", " + p.T("Hors du partage")
	}
	if p.Me != nil && p.Me.ID == m.ID {
		state += ", " + p.T("c’est toi")
	}
	return state
}

func (p page) count(n int, one, many string) string {
	if n == 1 {
		return p.T(one)
	}
	return p.Tf(many, n)
}

// menuStates : l'état actuel écrit sous chaque ligne du menu des réglages.
type menuStates struct{ Repeats, Trash, Journal, People, Access, Lists, Budgets, Ntfy string }

func (s *server) menuStates(c wctx) (m menuStates, err error) {
	pid, zero, one := c.page.P.ID, int64(0), int64(1)
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero})
	if err != nil {
		return m, err
	}
	running, monthly := 0, 0.0
	for _, b := range bills {
		if _, ok := runningRepeat(b); ok {
			running++
			if b.CategoryID != categoryReimburse {
				monthly += monthlyCost(b)
			}
		}
	}
	switch {
	case running == 0:
		m.Repeats = c.page.T("Aucune en cours")
	case c.page.P.ArchivedTs != nil || s.demo || monthly == 0:
		m.Repeats = c.page.count(running, "1 en cours", "%d en cours")
	default:
		m.Repeats = c.page.count(running, "1 en cours", "%d en cours") + c.page.Tf(", environ %s par mois", money(monthly))
	}
	trash, err := s.st.Bills(pid, BillFilter{Deleted: &one})
	if err != nil {
		return m, err
	}
	if m.Trash = c.page.count(len(trash), "1 dépense", "%d dépenses"); len(trash) == 0 {
		m.Trash = c.page.T("Vide")
	}
	entries, err := s.st.Journal(pid, 1)
	if err != nil {
		return m, err
	}
	if len(entries) > 0 {
		m.Journal = c.page.Tf("Dernière action le %s", time.Unix(entries[0].Ts, 0).Format("02/01/2006"))
	}
	var names []string
	for _, x := range c.members {
		names = append(names, x.Name)
	}
	if m.People = strings.Join(names, ", "); len(names) == 0 {
		m.People = c.page.T("Personne pour l’instant")
	}
	if c.page.Level >= levelMaintainer {
		categories, err := s.st.Labels(pid, labelSegments["categories"], "m")
		if err != nil {
			return m, err
		}
		modes, err := s.st.Labels(pid, labelSegments["moyens"], "m")
		if err != nil {
			return m, err
		}
		m.Lists = c.page.count(len(categories), "1 catégorie", "%d catégories") + ", " + c.page.count(len(modes), "1 moyen de paiement", "%d moyens de paiement")
	}
	return m, nil
}

func (s *server) webSettings(section string) whandler {
	return func(w http.ResponseWriter, r *http.Request, c wctx) error {
		return s.settingsPage(w, c, section, http.StatusOK, "")
	}
}

func (s *server) webSaveMember(w http.ResponseWriter, r *http.Request, c wctx) error {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	m := Member{ProjectID: c.page.P.ID}
	if id != 0 {
		var ok bool
		if m, ok = memberByID(c.members, id); !ok {
			return s.settingsPage(w, c, "personnes", http.StatusNotFound, c.page.T("Cette personne n’est plus dans le projet."))
		}
	}
	c.at = "member-" + strconv.FormatInt(id, 10)
	name := strings.TrimSpace(r.PostFormValue("name"))
	weight, parsed := parseAmount(r.PostFormValue("weight"))
	for _, o := range c.members {
		if o.Name == name && o.ID != id {
			return s.settingsPage(w, c, "personnes", http.StatusUnprocessableEntity, c.page.Tf("Il y a déjà « %s » dans ce projet.", name))
		}
	}
	switch {
	case name == "" || len(name) > 100 || strings.Contains(name, "/"):
		return s.settingsPage(w, c, "personnes", http.StatusUnprocessableEntity, c.page.T("Le nom est vide, trop long ou contient une barre oblique."))
	case !parsed || !okWeight(weight):
		c.atParts = true
		return s.settingsPage(w, c, "personnes", http.StatusUnprocessableEntity, c.page.Tf("Les parts de %s doivent être un nombre plus grand que zéro, un million au plus.", name))
	}
	m.Name, m.Weight, m.Activated, m.LastChanged = name, weight, r.PostFormValue("activated") == "1", s.now()
	if err := s.st.SaveMember(&m); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "member", name, 0, false)
	if id == 0 {
		return done(w, r, c.page.Base+"/reglages/personnes", "member-added")
	}
	return done(w, r, c.page.Base+"/reglages/personnes", "member-saved")
}

// webClaimMember relie une personne du projet au compte connecté, si ni l'un ni l'autre n'est déjà lié.
func (s *server) webClaimMember(w http.ResponseWriter, r *http.Request, c wctx) error {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	m, ok := memberByID(c.members, id)
	if !ok || m.UserID != nil || c.page.Me != nil {
		return s.settingsPage(w, c, "personnes", http.StatusUnprocessableEntity, c.page.T("Cette personne est déjà liée à un compte, ou ton compte l’est déjà."))
	}
	m.UserID, m.LastChanged = &c.uid, s.now()
	if err := s.st.SaveMember(&m); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages/personnes", "linked")
}

func (s *server) webRenameProject(w http.ResponseWriter, r *http.Request, c wctx) error {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 100 {
		c.at = "pname"
		return s.settingsPage(w, c, "projet", http.StatusUnprocessableEntity, c.page.T("Donne un nom au projet (100 caractères au plus)."))
	}
	p := *c.page.P
	p.Name, p.LastChanged = name, s.now()
	if err := s.st.SaveProject(&p, false); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages/projet", "renamed")
}
