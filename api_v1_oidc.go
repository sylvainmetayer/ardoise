package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// API v1, connexion par OpenID Connect (Pocket ID ou autre) pour l'appli.
// L'appli fait le parcours dans le navigateur avec PKCE et ne reçoit qu'un code. Elle le donne ici avec son
// vérificateur ; le serveur l'échange lui-même chez le fournisseur, qui ne l'accepte que pour notre client :
// un jeton obtenu par une autre appli du même fournisseur ne peut donc pas servir. Le serveur lit ensuite
// l'identité (userinfo, en TLS : pas de signature à vérifier) et rend un mot de passe d'appli Ardoise,
// révocable depuis « Mon compte ». Rien du fournisseur n'est gardé.

type oidc struct {
	issuer, clientID  string
	client            *http.Client
	mu                sync.Mutex
	tokenURL, userURL string // lus une fois dans la découverte du fournisseur
}

func newOIDC(issuer, clientID string) *oidc {
	if issuer == "" || clientID == "" {
		return nil
	}
	// Aucune redirection suivie : un 307 du fournisseur renverrait le code et son vérificateur ailleurs.
	return &oidc{issuer: strings.TrimRight(issuer, "/"), clientID: clientID, client: &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// checkIssuer refuse un fournisseur en clair : le code et le jeton y passeraient lisibles. Un poste local sert aux essais.
func checkIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
		return fmt.Errorf("-oidc-issuer %q : une adresse https est attendue", issuer)
	}
	return nil
}

func (o *oidc) getJSON(req *http.Request, v any) error {
	req.Header.Set("Accept", "application/json")
	res, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s : %d", req.URL.Path, res.StatusCode)
	}
	return json.Unmarshal(body, v)
}

func (o *oidc) endpoints() (string, string, error) {
	o.mu.Lock()
	tokenURL, userURL := o.tokenURL, o.userURL
	o.mu.Unlock()
	// Lu hors du verrou : un fournisseur lent ne met pas les demandes en file. Deux lectures en même temps sont sans effet.
	if tokenURL == "" {
		var d struct {
			Issuer   string `json:"issuer"`
			Token    string `json:"token_endpoint"`
			Userinfo string `json:"userinfo_endpoint"`
		}
		req, err := http.NewRequest("GET", o.issuer+"/.well-known/openid-configuration", nil)
		if err != nil {
			return "", "", err
		}
		if err := o.getJSON(req, &d); err != nil {
			return "", "", err
		}
		// Les adresses du fournisseur restent chez lui : pas d'appel vers un autre hôte sur la foi de sa réponse.
		if strings.TrimRight(d.Issuer, "/") != o.issuer || !strings.HasPrefix(d.Token, o.issuer+"/") || !strings.HasPrefix(d.Userinfo, o.issuer+"/") {
			return "", "", errors.New("découverte OIDC : émetteur différent ou adresses hors de l'émetteur")
		}
		tokenURL, userURL = d.Token, d.Userinfo
		o.mu.Lock()
		o.tokenURL, o.userURL = tokenURL, userURL
		o.mu.Unlock()
	}
	return tokenURL, userURL, nil
}

var errOIDCRefused = errors.New("refusé par le fournisseur d'identité")

// user échange le code et rend le nom d'utilisateur. errOIDCRefused : le code ne vaut rien (ou plus).
func (o *oidc) user(code, verifier, redirect string) (string, error) {
	tokenURL, userURL, err := o.endpoints()
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {redirect}, "client_id": {o.clientID}}
	req, err := http.NewRequest("POST", tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := o.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	json.Unmarshal(body, &tok)
	if len(tok.Error) > 60 {
		tok.Error = tok.Error[:60]
	}
	// 400 : le code ne vaut rien (ou plus), c'est un essai raté. Sauf quand le fournisseur nomme un réglage
	// (client inconnu, demande mal formée) : comme une panne, noté ici et jamais compté contre l'appelant.
	// shortcut: les fournisseurs ne nomment pas tous leurs erreurs comme la RFC 6749 ; à affiner au premier qui diffère.
	config := tok.Error == "invalid_client" || tok.Error == "unauthorized_client" || tok.Error == "invalid_request"
	if res.StatusCode == http.StatusBadRequest && !config {
		log.Printf("connexion OIDC : code refusé par le fournisseur (%q)", tok.Error)
		return "", errOIDCRefused
	}
	if res.StatusCode != http.StatusOK || tok.AccessToken == "" {
		return "", fmt.Errorf("jeton OIDC : réponse %d (%q) du fournisseur", res.StatusCode, tok.Error)
	}
	if req, err = http.NewRequest("GET", userURL, nil); err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	var info struct {
		Username string `json:"preferred_username"`
	}
	if err := o.getJSON(req, &info); err != nil {
		return "", err
	}
	return strings.TrimSpace(info.Username), nil
}

// apiAuthInfo dit à l'appli, qui ne connaît que l'adresse du serveur, comment s'y connecter.
func (s *server) apiAuthInfo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var o any
	if s.oidc != nil {
		o = map[string]string{"issuer": s.oidc.issuer, "client_id": s.oidc.clientID}
	}
	writeJSON(w, http.StatusOK, map[string]any{"oidc": o})
}

func (s *server) apiAuthOIDC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.oidc == nil {
		apiError(w, http.StatusNotFound, "this server has no OpenID Connect login")
		return
	}
	ip, now := s.clientIP(r), s.now()
	if s.fails.blocked(ip, now) {
		apiError(w, http.StatusTooManyRequests, "too many failed logins, retry later")
		return
	}
	var in struct {
		Code     string `json:"code"`
		Verifier string `json:"code_verifier"`
		Redirect string `json:"redirect_uri"`
		Device   string `json:"device"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyMax)).Decode(&in); err != nil ||
		in.Code == "" || in.Verifier == "" || in.Redirect == "" {
		apiError(w, http.StatusBadRequest, "code, code_verifier and redirect_uri are required")
		return
	}
	user, err := s.oidc.user(in.Code, in.Verifier, in.Redirect)
	if errors.Is(err, errOIDCRefused) {
		s.fails.fail(ip, now)
		apiError(w, http.StatusUnauthorized, "the identity provider refused this code")
		return
	} else if err != nil {
		log.Printf("connexion OIDC : %v", err)
		apiError(w, http.StatusBadGateway, "the identity provider could not be reached or refused the request")
		return
	}
	// Le nom d'utilisateur du fournisseur est le compte Ardoise, comme l'en-tête du proxy sur le web : pris tel
	// quel, casse comprise, pour désigner le même compte. Ni espace ni « : » (identifiant de MoneyBuster).
	if user == "" || utf8.RuneCountInString(user) > 64 || strings.ContainsFunc(user, func(r rune) bool { return r == ':' || !unicode.IsGraphic(r) || unicode.IsSpace(r) }) {
		apiError(w, http.StatusForbidden, "the identity provider gave no usable username")
		return
	}
	label := "Appli Ardoise"
	// Le nom de l'appareil s'affiche dans « Mon compte » : rien d'invisible qui maquillerait la liste.
	keep := func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}
	if d := strings.TrimSpace(strings.Map(keep, in.Device)); d != "" {
		if r := []rune(d); len(r) > 40 {
			d = string(r[:40])
		}
		label += " (" + d + ")"
	}
	token, err := s.st.NewAppPassword(user, label, now)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "user": user})
}
