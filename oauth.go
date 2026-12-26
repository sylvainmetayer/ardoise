package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Connexion OAuth du serveur MCP (#67), pour les connecteurs de claude.ai : l'assistant ne reçoit plus un jeton copié
// à la main, il le demande lui-même (MCP, spécification d'autorisation : RFC 9728, RFC 8414, RFC 7591, RFC 8707, PKCE).
//
// Éteinte par défaut : -mcp-oauth, avec -public-url (l'adresse vue du dehors est l'identifiant du serveur).
// Ardoise est à la fois le serveur de ressource et le serveur d'autorisation. La page d'accord est une page du web, donc
// derrière le proxy qui identifie la personne ; tout le reste (métadonnées, enregistrement, échange de jeton, MCP)
// est sans proxy, comme /api/v1/*.
//
// Un « accès » (oauth_grants) est une ligne par assistant connecté : jeton d'accès d'une heure et jeton de
// renouvellement, tous deux gardés hachés. Chaque renouvellement remplace les deux ; rejouer un ancien jeton de
// renouvellement supprime l'accès (il a été copié). Retirer l'accès depuis « Mon compte » supprime la ligne :
// le jeton cesse de marcher à l'appel suivant. Un jeton OAuth n'ouvre que /api/v1/mcp et que la ressource pour
// laquelle il a été émis ; les mots de passe d'appli et les jetons de lien continuent de passer comme avant.
//
// Pas de CIMD (document de métadonnées du client) : il obligerait le serveur à aller chercher une adresse choisie
// par l'appelant. L'enregistrement dynamique suffit à Claude, et les adresses de retour sont limitées plus bas.

const (
	oauthScope        = "ardoise"
	oauthAccessLife   = 3600
	oauthRefreshLife  = 90 * 24 * 3600
	oauthCodeLife     = 60
	oauthGrantsMax    = 20  // par compte : le plus ancien cède la place
	oauthClientsMax   = 200 // clients enregistrés gardés : les plus anciens sont oubliés
	oauthCodesMax     = 500
	oauthAccessPrefix = "oat_"
	oauthRefreshPref  = "ort_"
	oauthCallback     = "https://claude.ai/api/mcp/auth_callback"
)

var errExpired = errors.New("expired")

func (s *server) oauthResource() string { return s.publicURL + apiV1 + "/mcp" }

// checkOAuthURL : -public-url est l'identifiant du serveur, sans chemin, en https (http seulement pour un essai local).
func checkOAuthURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
		return errors.New("-mcp-oauth demande -public-url sous la forme https://hôte, sans chemin")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return errors.New("-mcp-oauth demande une adresse https (http seulement sur localhost)")
	}
	return nil
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

// redirectAllowed : seules adresses de retour acceptées, à l'enregistrement comme à la demande : le retour de
// claude.ai, ou un client local (Claude Code, outils de test) sur la boucle locale, port au choix.
func redirectAllowed(raw string) bool {
	if raw == oauthCallback {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && isLoopback(u.Hostname()) && u.Port() != "" && u.Path != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(raw, "\\ ")
}

// printable garde d'un nom choisi par le client ce qui s'affiche sans surprise.
func printable(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

func randHex(n int) (string, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

// pkceOK : le vérificateur (RFC 7636 : 43 à 128 caractères non réservés) donne le défi S256.
func pkceOK(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || strings.IndexFunc(verifier, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune("-._~", r))
	}) >= 0 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// --- Base

type oauthGrant struct {
	ID                int64
	UserID            string
	Client            string
	Write             bool
	Resource          string
	Created, LastUsed int64
}

func (s *Store) SaveOAuthClient(id, name string, uris []string, now int64) error {
	j, _ := json.Marshal(uris)
	if _, err := s.db.Exec(`INSERT INTO oauth_clients(id, name, redirect_uris, created) VALUES(?,?,?,?)`, id, name, string(j), now); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM oauth_clients WHERE id NOT IN (SELECT id FROM oauth_clients ORDER BY created DESC, rowid DESC LIMIT ?)`, oauthClientsMax)
	return err
}

func (s *Store) OAuthClient(id string) (name string, uris []string, err error) {
	var j string
	err = s.db.QueryRow(`SELECT name, redirect_uris FROM oauth_clients WHERE id=?`, id).Scan(&name, &j)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errNotFound
	}
	if err == nil {
		err = json.Unmarshal([]byte(j), &uris)
	}
	return
}

// NewOAuthGrant crée l'accès et rend ses deux jetons. Au-delà de oauthGrantsMax, le plus ancien du compte est retiré.
func (s *Store) NewOAuthGrant(uid, client, name, resource string, write bool, now int64) (access, refresh string, err error) {
	if err = s.EnsureUser(uid); err != nil {
		return
	}
	if access, refresh, err = newOAuthTokens(); err != nil {
		return
	}
	if _, err = s.db.Exec(`INSERT INTO oauth_grants(user_id, client_id, client_name, write, resource, access_hash, access_exp, refresh_hash, refresh_exp, created)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, uid, client, name, write, resource, hashToken(access), now+oauthAccessLife, hashToken(refresh), now+oauthRefreshLife, now); err != nil {
		return
	}
	_, err = s.db.Exec(`DELETE FROM oauth_grants WHERE user_id=? AND id NOT IN (SELECT id FROM oauth_grants WHERE user_id=? ORDER BY id DESC LIMIT ?)`, uid, uid, oauthGrantsMax)
	return
}

func newOAuthTokens() (access, refresh string, err error) {
	a, err := randHex(32)
	if err != nil {
		return
	}
	r, err := randHex(32)
	return oauthAccessPrefix + a, oauthRefreshPref + r, err
}

// OAuthAccess rend l'accès d'un jeton d'accès. errExpired : le jeton est connu mais périmé.
func (s *Store) OAuthAccess(token string, now int64) (oauthGrant, error) {
	var g oauthGrant
	var exp int64
	err := s.db.QueryRow(`SELECT id, user_id, client_id, write, resource, access_exp FROM oauth_grants WHERE access_hash=?`, hashToken(token)).
		Scan(&g.ID, &g.UserID, &g.Client, &g.Write, &g.Resource, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return g, errNotFound
	}
	if err == nil && exp < now {
		return g, errExpired
	}
	if err == nil { // la date de dernier usage sert à « Mon compte » : pas d'écriture à chaque appel
		_, err = s.db.Exec(`UPDATE oauth_grants SET last_used=? WHERE id=? AND last_used<?`, now, g.ID, now-60)
	}
	return g, err
}

// RotateOAuth remplace les deux jetons d'un accès à partir de son jeton de renouvellement, en une seule requête :
// deux renouvellements simultanés ne réussissent pas tous les deux. Un jeton déjà remplacé supprime l'accès.
func (s *Store) RotateOAuth(client, refresh string, now int64) (g oauthGrant, newAccess, newRefresh string, err error) {
	if newAccess, newRefresh, err = newOAuthTokens(); err != nil {
		return
	}
	old := hashToken(refresh)
	res, err := s.db.Exec(`UPDATE oauth_grants SET prev_refresh_hash=refresh_hash, refresh_hash=?, access_hash=?, access_exp=?, refresh_exp=?
		WHERE refresh_hash=? AND client_id=? AND refresh_exp>=?`, hashToken(newRefresh), hashToken(newAccess), now+oauthAccessLife, now+oauthRefreshLife, old, client, now)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 1 {
		err = s.db.QueryRow(`SELECT id, user_id, client_id, write, resource FROM oauth_grants WHERE refresh_hash=?`, hashToken(newRefresh)).
			Scan(&g.ID, &g.UserID, &g.Client, &g.Write, &g.Resource)
		return
	}
	if _, err = s.db.Exec(`DELETE FROM oauth_grants WHERE prev_refresh_hash=? AND client_id=?`, old, client); err == nil {
		err = errNotFound
	}
	return
}

type OAuthAccessRow struct {
	ID                        int64
	Name                      string
	Write                     bool
	Created, LastUsed, Expire int64
}

func (s *Store) OAuthGrants(uid string) ([]OAuthAccessRow, error) {
	rows, err := s.db.Query(`SELECT id, client_name, write, created, last_used, refresh_exp FROM oauth_grants WHERE user_id=? ORDER BY id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OAuthAccessRow
	for rows.Next() {
		var g OAuthAccessRow
		if err := rows.Scan(&g.ID, &g.Name, &g.Write, &g.Created, &g.LastUsed, &g.Expire); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) DeleteOAuthGrant(uid string, id int64) error {
	_, err := s.db.Exec(`DELETE FROM oauth_grants WHERE user_id=? AND id=?`, uid, id)
	return err
}

// --- Codes d'autorisation : en mémoire, à usage unique, une minute.

type oauthCode struct {
	uid, client, redirect, challenge, resource string
	write                                      bool
	exp                                        int64
}

type oauthCodes struct {
	mu sync.Mutex
	m  map[string]oauthCode
}

func (o *oauthCodes) put(code string, c oauthCode, now int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = map[string]oauthCode{}
	}
	for k, v := range o.m {
		if v.exp < now {
			delete(o.m, k)
		}
	}
	if len(o.m) >= oauthCodesMax { // la page d'accord est derrière le proxy : ce plafond n'est qu'une garde
		for k := range o.m {
			delete(o.m, k)
			break
		}
	}
	o.m[code] = c
}

// take rend le code et le retire, que l'échange réussisse ou non.
func (o *oauthCodes) take(code string, now int64) (oauthCode, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c, ok := o.m[code]
	delete(o.m, code)
	return c, ok && c.exp >= now
}

// --- Routes sans proxy

func (s *server) oauthRoutes(mux *http.ServeMux) {
	if !s.oauth {
		return
	}
	meta := func(doc map[string]any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			writeJSON(w, http.StatusOK, doc)
		}
	}
	prm := meta(map[string]any{"resource": s.oauthResource(), "resource_name": "Ardoise", "authorization_servers": []string{s.publicURL},
		"scopes_supported": []string{oauthScope}, "bearer_methods_supported": []string{"header"}})
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", prm)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource"+apiV1+"/mcp", prm)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", meta(map[string]any{
		"issuer": s.publicURL, "authorization_endpoint": s.publicURL + "/compte/autoriser",
		"token_endpoint": s.publicURL + apiV1 + "/oauth/token", "registration_endpoint": s.publicURL + apiV1 + "/oauth/register",
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported": []string{oauthScope}, "authorization_response_iss_parameter_supported": true}))
	mux.HandleFunc("POST "+apiV1+"/oauth/register", s.oauthRegister)
	mux.HandleFunc("POST "+apiV1+"/oauth/token", s.oauthToken)
}

func oauthFail(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// oauthRegister : enregistrement dynamique (RFC 7591), client public seulement. Chaque appel compte dans la limite
// de l'adresse : les serveurs d'Anthropic en font un par connexion, dix en dix minutes suffisent à un foyer.
func (s *server) oauthRegister(w http.ResponseWriter, r *http.Request) {
	ip, now := s.clientIP(r), s.now()
	if s.oauthLim.blocked(ip, now) {
		oauthFail(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many requests, retry later")
		return
	}
	s.oauthLim.fail(ip, now)
	var in struct {
		Name       string   `json:"client_name"`
		Redirects  []string `json:"redirect_uris"`
		AuthMethod string   `json:"token_endpoint_auth_method"`
		Grants     []string `json:"grant_types"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyMax)).Decode(&in); err != nil {
		oauthFail(w, http.StatusBadRequest, "invalid_client_metadata", "the body must be a JSON object")
		return
	}
	bad := len(in.Redirects) == 0 || len(in.Redirects) > 5 || (in.AuthMethod != "" && in.AuthMethod != "none")
	for _, g := range in.Grants {
		bad = bad || (g != "authorization_code" && g != "refresh_token")
	}
	for _, u := range in.Redirects {
		bad = bad || !redirectAllowed(u)
	}
	if bad {
		oauthFail(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must be the claude.ai callback or http loopback addresses with a port; only public clients (token_endpoint_auth_method none) are served")
		return
	}
	name := printable(in.Name, 60)
	if name == "" {
		name = "Assistant"
	}
	id, err := randHex(16)
	if err == nil {
		err = s.st.SaveOAuthClient("c_"+id, name, in.Redirects, now)
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"client_id": "c_" + id, "client_name": name, "redirect_uris": in.Redirects, "client_id_issued_at": now,
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
}

// oauthToken : l'échange du code (avec le vérificateur PKCE) et le renouvellement. Le corps est un formulaire.
func (s *server) oauthToken(w http.ResponseWriter, r *http.Request) {
	ip, now := s.clientIP(r), s.now()
	if s.oauthLim.blocked(ip, now) {
		oauthFail(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many failed requests, retry later")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		oauthFail(w, http.StatusBadRequest, "invalid_request", "the body must be application/x-www-form-urlencoded")
		return
	}
	refuse := func(status int, code, desc string) {
		s.oauthLim.fail(ip, now)
		oauthFail(w, status, code, desc)
	}
	client, resource := r.PostFormValue("client_id"), r.PostFormValue("resource")
	if resource != "" && resource != s.oauthResource() {
		refuse(http.StatusBadRequest, "invalid_target", "unknown resource")
		return
	}
	var access, refresh string
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		c, ok := s.oauthCodes.take(r.PostFormValue("code"), now)
		if !ok || c.client != client || c.redirect != r.PostFormValue("redirect_uri") || !pkceOK(r.PostFormValue("code_verifier"), c.challenge) ||
			(resource != "" && resource != c.resource) {
			refuse(http.StatusBadRequest, "invalid_grant", "this code is unknown, expired, already used or does not match")
			return
		}
		name, _, err := s.st.OAuthClient(client)
		if err == nil {
			access, refresh, err = s.st.NewOAuthGrant(c.uid, client, name, c.resource, c.write, now)
		}
		if err != nil {
			serverError(w, err)
			return
		}
		writeToken(w, access, refresh)
	case "refresh_token":
		g, access, refresh, err := s.st.RotateOAuth(client, r.PostFormValue("refresh_token"), now)
		if errors.Is(err, errNotFound) || (err == nil && resource != "" && resource != g.Resource) {
			refuse(http.StatusBadRequest, "invalid_grant", "this refresh token is unknown, expired or was already used")
			return
		} else if err != nil {
			serverError(w, err)
			return
		}
		writeToken(w, access, refresh)
	default:
		refuse(http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func writeToken(w http.ResponseWriter, access, refresh string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": oauthAccessLife, "refresh_token": refresh, "scope": oauthScope})
}

// --- Page d'accord (derrière le proxy)

type oauthPage struct {
	page
	User, ClientName, Host, ClientID, RedirectURI, State, Challenge, Resource string
	Bad, Back, Write                                                          bool
	Link                                                                      template.URL
}

// oauthAsk contrôle la demande. Client ou adresse de retour inconnus : page d'erreur, jamais de redirection vers
// une adresse non enregistrée. Autre défaut : renvoi à l'adresse de retour avec l'erreur (code non vide).
func (s *server) oauthAsk(c wctx, get func(string) string) (p oauthPage, code string) {
	c.page.Title, c.page.Bare = c.page.T("Autoriser un assistant"), true
	p = oauthPage{page: c.page, User: c.uid, ClientID: get("client_id"), RedirectURI: get("redirect_uri"), State: printable(get("state"), 512),
		Challenge: get("code_challenge"), Resource: get("resource")}
	name, uris, err := s.st.OAuthClient(p.ClientID)
	if err != nil || !slices.Contains(uris, p.RedirectURI) {
		p.Bad = true
		return
	}
	p.ClientName = name
	if u, err := url.Parse(p.RedirectURI); err == nil {
		p.Host = u.Host
	}
	switch {
	case get("response_type") != "code":
		code = "unsupported_response_type"
	case get("code_challenge_method") != "S256" || len(p.Challenge) != 43 || strings.Trim(p.Challenge, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "":
		code = "invalid_request"
	case p.Resource != "" && p.Resource != s.oauthResource():
		code = "invalid_target"
	}
	return
}

// oauthBack : l'adresse de retour avec le résultat, l'état de l'assistant et l'émetteur (RFC 9207).
func (s *server) oauthBack(p oauthPage, kv ...string) string {
	u, _ := url.Parse(p.RedirectURI)
	q := u.Query()
	for i := 0; i < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	if p.State != "" {
		q.Set("state", p.State)
	}
	q.Set("iss", s.publicURL)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *server) webOAuthAsk(w http.ResponseWriter, r *http.Request, c wctx) error {
	w.Header().Set("X-Frame-Options", "DENY") // avec frame-ancestors du web : la page ne s'encadre pas, même dans un vieux navigateur
	w.Header().Set("Cache-Control", "no-store")
	p, code := s.oauthAsk(c, r.URL.Query().Get)
	if p.Bad {
		return s.render(w, http.StatusBadRequest, "autoriser.html", p)
	}
	if code != "" {
		http.Redirect(w, r, s.oauthBack(p, "error", code), http.StatusFound)
		return nil
	}
	p.Write = true
	return s.render(w, http.StatusOK, "autoriser.html", p)
}

func (s *server) webOAuthDone(w http.ResponseWriter, r *http.Request, c wctx) error {
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "no-store")
	p, code := s.oauthAsk(c, r.PostFormValue)
	if p.Bad {
		return s.render(w, http.StatusBadRequest, "autoriser.html", p)
	}
	link := ""
	switch {
	case code != "":
		link = s.oauthBack(p, "error", code)
	case r.PostFormValue("decision") != "allow":
		link = s.oauthBack(p, "error", "access_denied")
	default:
		code, err := randHex(32)
		if err != nil {
			return err
		}
		res := p.Resource
		if res == "" {
			res = s.oauthResource()
		}
		s.oauthCodes.put(code, oauthCode{uid: c.uid, client: p.ClientID, redirect: p.RedirectURI, challenge: p.Challenge, resource: res,
			write: r.PostFormValue("access") != "read", exp: s.now() + oauthCodeLife}, s.now())
		link = s.oauthBack(p, "code", code)
	}
	// Une redirection après un formulaire est refusée par form-action 'self' : comme pour l'appli, la page repart d'elle-même.
	p.Back, p.Link = true, template.URL(link)
	p.Refresh = template.HTMLAttr(`content="0;url=` + html.EscapeString(link) + `"`)
	return s.render(w, http.StatusOK, "autoriser.html", p)
}

func (s *server) webOAuthRemove(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := s.st.DeleteOAuthGrant(c.uid, pathID(r, "id")); err != nil {
		return err
	}
	return done(w, r, "/compte", "assistant-removed")
}

func (s *server) oauthRows(uid string) ([]map[string]any, error) {
	gs, err := s.st.OAuthGrants(uid)
	var out []map[string]any
	day := func(t int64) string { return time.Unix(t, 0).Format("02/01/2006") }
	for _, g := range gs {
		row := map[string]any{"ID": g.ID, "Name": g.Name, "Write": g.Write, "Created": day(g.Created), "Used": ""}
		if g.LastUsed > 0 {
			row["Used"] = day(g.LastUsed)
		}
		out = append(out, row)
	}
	return out, err
}
