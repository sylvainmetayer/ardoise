package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Connexion de l'appli par le site, sans recopier de mot de passe d'appli, et déconnexion qui révoque.
//
// L'appli ouvre /compte/appli dans le navigateur avec un défi (S256 d'un secret qu'elle garde). La personne,
// identifiée par le proxy comme sur tout le site, confirme ; le site renvoie vers l'appli un code à usage unique.
// L'appli l'échange sur /api/v1/auth/code en montrant le secret : une autre appli qui capterait le retour
// (même schéma d'adresse) n'a que le code, qui ne vaut rien sans lui. Le même principe que PKCE.
//
// Ce qui reste à la charge de la personne : une appli malveillante peut ouvrir elle-même cette page avec son
// propre défi. Seule la confirmation l'arrête, d'où le texte de la page, qui ne présente pas le nom de
// l'appareil comme sûr. Les codes vivent en mémoire : un redémarrage dans les deux minutes fait recommencer.

const (
	appScheme   = "dev.sylvain.ardoise:/site" // retour vers l'appli Android
	appCodeLife = 120                         // secondes
	appCodesMax = 5                           // par compte : le plus ancien cède la place
)

type appCode struct {
	uid, challenge, device string
	exp                    int64
}

type appCodes struct {
	mu sync.Mutex
	m  map[string]appCode
}

func (a *appCodes) put(code string, c appCode, now int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]appCode{}
	}
	mine, oldest := 0, ""
	for k, v := range a.m {
		if v.exp < now {
			delete(a.m, k)
		} else if v.uid == c.uid {
			if mine++; oldest == "" || v.exp < a.m[oldest].exp {
				oldest = k
			}
		}
	}
	if mine >= appCodesMax {
		delete(a.m, oldest)
	}
	a.m[code] = c
}

// take rend le code et le retire : il ne sert qu'une fois, que l'échange réussisse ou non.
func (a *appCodes) take(code string, now int64) (appCode, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.m[code]
	delete(a.m, code)
	return c, ok && c.exp >= now
}

func urlSafe(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// deviceName garde du nom de l'appareil ce qui s'affiche sans surprise.
func deviceName(d string) string {
	d = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, d))
	if r := []rune(d); len(r) > 40 {
		d = string(r[:40])
	}
	return d
}

func appLabel(device string) string {
	if d := deviceName(device); d != "" {
		return "Appli Ardoise (" + d + ")"
	}
	return "Appli Ardoise"
}

type appPage struct {
	page
	User, Challenge, OAuthState, Device string
	Bad                                 bool
	Link                                template.URL
}

func (s *server) appPageData(r *http.Request, c wctx, get func(string) string) (appPage, bool) {
	c.page.Title, c.page.Bare = c.page.T("Connecter l’appli Ardoise"), true
	p := appPage{page: c.page, User: c.uid, Challenge: get("challenge"), OAuthState: get("state"), Device: deviceName(get("device"))}
	if p.Device == "" {
		p.Device = "Android"
	}
	// Le défi est un SHA-256 en base64 sans remplissage : 43 caractères.
	p.Bad = !urlSafe(p.Challenge, 43, 43) || !urlSafe(p.OAuthState, 16, 128)
	return p, !p.Bad
}

func (s *server) webAppLogin(w http.ResponseWriter, r *http.Request, c wctx) error {
	p, ok := s.appPageData(r, c, r.URL.Query().Get)
	status := http.StatusOK
	if !ok {
		status = http.StatusBadRequest
	}
	return s.render(w, status, "appli.html", p)
}

func (s *server) webAppLoginDone(w http.ResponseWriter, r *http.Request, c wctx) error {
	p, ok := s.appPageData(r, c, r.PostFormValue)
	if !ok {
		return s.render(w, http.StatusBadRequest, "appli.html", p)
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	code := hex.EncodeToString(raw)
	s.appCodes.put(code, appCode{uid: c.uid, challenge: p.Challenge, device: p.Device, exp: s.now() + appCodeLife}, s.now())
	link := appScheme + "?code=" + code + "&state=" + url.QueryEscape(p.OAuthState)
	p.Link = template.URL(link)
	p.Refresh = template.HTMLAttr(`content="0;url=` + html.EscapeString(link) + `"`)
	w.Header().Set("Cache-Control", "no-store")
	return s.render(w, http.StatusOK, "appli.html", p)
}

// apiAuthCode échange le code du site contre un mot de passe d'appli, si l'appli montre le secret du défi.
func (s *server) apiAuthCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip, now := s.clientIP(r), s.now()
	if s.fails.blocked(ip, now) {
		apiError(w, http.StatusTooManyRequests, "too many failed logins, retry later")
		return
	}
	var in struct {
		Code     string `json:"code"`
		Verifier string `json:"code_verifier"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyMax)).Decode(&in); err != nil ||
		in.Code == "" || !urlSafe(in.Verifier, 43, 128) {
		apiError(w, http.StatusBadRequest, "code and code_verifier are required")
		return
	}
	c, ok := s.appCodes.take(in.Code, now)
	sum := sha256.Sum256([]byte(in.Verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if !ok || subtle.ConstantTimeCompare([]byte(want), []byte(c.challenge)) != 1 || utf8.RuneCountInString(c.uid) == 0 {
		s.fails.fail(ip, now)
		apiError(w, http.StatusUnauthorized, "this code is unknown, expired or already used")
		return
	}
	token, err := s.st.NewAppPassword(c.uid, appLabel(c.device), now)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "user": c.uid})
}

// apiRevoke retire le mot de passe d'appli qui sert à cet appel : la déconnexion de l'appli.
// Un lien d'invité n'appartient pas à l'invité : il reste, seul le téléphone l'oublie.
func (s *server) apiRevoke(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	if c.share == nil {
		_, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if _, err := s.st.db.Exec(`DELETE FROM app_passwords WHERE hash=?`, hashToken(strings.TrimSpace(token))); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
