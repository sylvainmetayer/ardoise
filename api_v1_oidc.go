package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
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
	return &oidc{issuer: strings.TrimRight(issuer, "/"), clientID: clientID, client: &http.Client{Timeout: 10 * time.Second}}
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
	defer o.mu.Unlock()
	if o.tokenURL == "" {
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
		if strings.TrimRight(d.Issuer, "/") != o.issuer || d.Token == "" || d.Userinfo == "" {
			return "", "", errors.New("découverte OIDC : émetteur différent ou adresses manquantes")
		}
		o.tokenURL, o.userURL = d.Token, d.Userinfo
	}
	return o.tokenURL, o.userURL, nil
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
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode >= 400 && res.StatusCode < 500 {
		return "", errOIDCRefused
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(body, &tok) != nil || tok.AccessToken == "" {
		return "", fmt.Errorf("jeton OIDC : réponse %d inattendue", res.StatusCode)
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
		serverError(w, err)
		return
	}
	// Le nom d'utilisateur du fournisseur est le compte Ardoise, comme l'en-tête du proxy sur le web.
	if user == "" || utf8.RuneCountInString(user) > 64 {
		apiError(w, http.StatusForbidden, "the identity provider gave no usable username")
		return
	}
	label := "Appli Ardoise"
	if d := strings.TrimSpace(in.Device); d != "" {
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
