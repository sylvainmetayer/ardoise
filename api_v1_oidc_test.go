package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestAPIv1OIDC(t *testing.T) {
	srv, _, _ := petiteSetup(t)
	h := srv.routes()
	post := func(body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", apiV1+"/auth/oidc", strings.NewReader(body)))
		var obj map[string]any
		json.Unmarshal(rec.Body.Bytes(), &obj)
		return rec.Code, obj
	}
	// Sans réglage : l'appli apprend qu'il n'y a pas d'OIDC, et la route d'échange n'existe pas.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", apiV1+"/auth", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"oidc":null`) {
		t.Errorf("auth sans OIDC : %d %s", rec.Code, rec.Body)
	}
	if code, _ := post(`{"code":"c","code_verifier":"v","redirect_uri":"app:/x"}`); code != http.StatusNotFound {
		t.Errorf("échange sans OIDC : %d", code)
	}

	// Faux fournisseur : n'accepte que le code « bon », pour notre client, avec le bon vérificateur.
	username := "alice"
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer other.Close()
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": idp.URL, "token_endpoint": idp.URL + "/token", "userinfo_endpoint": idp.URL + "/userinfo"})
		case "/token":
			r.ParseForm()
			switch r.Form.Get("code") {
			case "ailleurs":
				http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
				return
			case "sature":
				http.Error(w, `{"error":"slow_down"}`, http.StatusTooManyRequests)
				return
			case "reglage":
				http.Error(w, `{"error":"invalid_client"}`, http.StatusBadRequest)
				return
			}
			if r.Form.Get("code") != "bon" || r.Form.Get("client_id") != "ardoise-appli" || r.Form.Get("code_verifier") != "v" ||
				r.Form.Get("redirect_uri") != "app:/x" || r.Form.Get("grant_type") != "authorization_code" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": "jeton-du-fournisseur"})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer jeton-du-fournisseur" {
				http.Error(w, "non", http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"preferred_username": username})
		}
	}))
	defer idp.Close()
	srv.oidc = newOIDC(idp.URL+"/", "ardoise-appli")

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", apiV1+"/auth", nil))
	if !strings.Contains(rec.Body.String(), `"client_id":"ardoise-appli"`) || !strings.Contains(rec.Body.String(), idp.URL) {
		t.Errorf("auth avec OIDC : %s", rec.Body)
	}
	code, out := post(`{"code":"bon","code_verifier":"v","redirect_uri":"app:/x","device":"Pi\u202exel"}`)
	if pws, _ := srv.st.AppPasswords("alice"); code == 200 && !strings.HasSuffix(pws[len(pws)-1].Label, "(Pixel)") {
		t.Errorf("nom de l'appareil : %q", pws[len(pws)-1].Label)
	}
	if code != 200 || out["user"] != "alice" {
		t.Fatalf("échange : %d %v", code, out)
	}
	// Le jeton rendu est un mot de passe d'appli du compte, nommé d'après l'appareil et révocable.
	if c, me, _ := apiGet(t, h, out["token"].(string), "/me"); c != 200 || me["user"] != "alice" {
		t.Errorf("/me avec le jeton rendu : %d %v", c, me)
	}
	pws, _ := srv.st.AppPasswords("alice")
	if len(pws) == 0 || !strings.Contains(pws[len(pws)-1].Label+pws[0].Label, "Pixel") {
		t.Errorf("mot de passe d'appli non listé : %+v", pws)
	}
	// Un nom inconnu crée le compte, comme sur le web.
	username = "nouvelle"
	if code, out := post(`{"code":"bon","code_verifier":"v","redirect_uri":"app:/x"}`); code != 200 || out["user"] != "nouvelle" {
		t.Errorf("compte créé : %d %v", code, out)
	}
	for _, bad := range []string{"", "a b", "a:b", "a\u202eb", strings.Repeat("x", 65)} {
		username = bad
		if code, _ := post(`{"code":"bon","code_verifier":"v","redirect_uri":"app:/x"}`); code != http.StatusForbidden {
			t.Errorf("nom d'utilisateur %q : %d", bad, code)
		}
	}
	// Une redirection du fournisseur n'est pas suivie (le code partirait ailleurs) ; une panne ou un mauvais
	// réglage ne compte pas comme un essai raté.
	for i := 0; i < 45; i++ {
		for _, c := range []string{"ailleurs", "sature", "reglage"} {
			if code, _ := post(`{"code":"` + c + `","code_verifier":"v","redirect_uri":"app:/x"}`); code != http.StatusBadGateway {
				t.Fatalf("code %q, essai %d : %d", c, i, code)
			}
		}
	}
	if elsewhere != 0 {
		t.Errorf("%d appels partis vers un autre hôte", elsewhere)
	}
	for issuer, ok := range map[string]bool{"https://id.example": true, "http://127.0.0.1:9": true, "http://id.example": false, "id.example": false} {
		if err := checkIssuer(issuer); (err == nil) != ok {
			t.Errorf("checkIssuer(%q) : %v", issuer, err)
		}
	}
	// Un fournisseur qui annonce ses adresses chez un autre hôte est refusé.
	lying := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": "http://" + r.Host, "token_endpoint": other.URL + "/token", "userinfo_endpoint": other.URL + "/userinfo"})
	}))
	defer lying.Close()
	if _, err := newOIDC(lying.URL, "x").user("bon", "v", "app:/x"); err == nil || elsewhere != 0 {
		t.Errorf("découverte vers un autre hôte : %v, %d appels", err, elsewhere)
	}
	if code, _ := post(`{"code":"bon"}`); code != http.StatusBadRequest {
		t.Errorf("demande incomplète : %d", code)
	}
	// Un mauvais code est refusé et compte comme un essai raté : au bout d'un moment, plus rien ne passe.
	last := 0
	for i := 0; i < 40; i++ {
		last, _ = post(`{"code":"faux","code_verifier":"v","redirect_uri":"app:/x"}`)
		if i == 0 && last != http.StatusUnauthorized {
			t.Errorf("mauvais code : %d", last)
		}
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("après 40 mauvais codes : %d", last)
	}
}

func TestAPIv1SiteLoginAndRevoke(t *testing.T) {
	srv, alice, _ := petiteSetup(t)
	h := srv.routes()
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := strings.Repeat("e", 20)
	// La page de confirmation, puis le code confié à l'appli par l'adresse de retour.
	if rec := alice.do("GET", "/compte/appli?challenge="+challenge+"&state="+state+"&device=Pixel", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Pixel") {
		t.Fatalf("page de confirmation : %d", rec.Code)
	} else if strings.Contains(rec.Body.String(), "live.js") {
		t.Error("la page de connexion surveille un projet qui n'existe pas") // l'état de la demande n'est pas celui d'un projet
	}
	if rec := alice.do("GET", "/compte/appli?challenge=court&state="+state, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("défi mal formé : %d", rec.Code)
	}
	if rec := alice.do("POST", "/compte/appli", url.Values{"challenge": {challenge}, "state": {"court"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("état trop court : %d", rec.Code)
	}
	// Une autre page ne peut pas confirmer à la place de la personne.
	if rec := alice.do("POST", "/compte/appli", url.Values{"challenge": {challenge}, "state": {state}}, "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden {
		t.Errorf("confirmation venue d'un autre site : %d", rec.Code)
	}
	// Au plus appCodesMax codes en attente par compte : le plus ancien cède la place.
	for i := 0; i < appCodesMax+3; i++ {
		alice.do("POST", "/compte/appli", url.Values{"challenge": {challenge}, "state": {state}})
	}
	if n := len(srv.appCodes.m); n != appCodesMax {
		t.Errorf("%d codes en attente, attendu %d", n, appCodesMax)
	}
	code := func() string {
		rec := alice.do("POST", "/compte/appli", url.Values{"challenge": {challenge}, "state": {state}, "device": {"Pixel"}})
		m := regexp.MustCompile(`dev\.sylvain\.ardoise:/site\?code=([0-9a-f]{32})&amp;state=` + state).FindStringSubmatch(rec.Body.String())
		if rec.Code != 200 || m == nil {
			t.Fatalf("retour vers l'appli : %d %s", rec.Code, rec.Body)
		}
		return m[1]
	}
	post := func(body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", apiV1+"/auth/code", strings.NewReader(body)))
		var obj map[string]any
		json.Unmarshal(rec.Body.Bytes(), &obj)
		return rec.Code, obj
	}
	// Sans le secret du défi, le code ne vaut rien, et il est perdu : il ne sert qu'une fois.
	c1 := code()
	if st, _ := post(`{"code":"` + c1 + `","code_verifier":"` + strings.Repeat("x", 43) + `"}`); st != http.StatusUnauthorized {
		t.Errorf("mauvais secret : %d", st)
	}
	if st, _ := post(`{"code":"` + c1 + `","code_verifier":"` + verifier + `"}`); st != http.StatusUnauthorized {
		t.Errorf("code déjà présenté : %d", st)
	}
	c2 := code()
	st, out := post(`{"code":"` + c2 + `","code_verifier":"` + verifier + `"}`)
	if st != 200 || out["user"] != "alice" {
		t.Fatalf("échange : %d %v", st, out)
	}
	if st, _ := post(`{"code":"` + c2 + `","code_verifier":"` + verifier + `"}`); st != http.StatusUnauthorized {
		t.Errorf("code rejoué : %d", st)
	}
	// Un code périmé est refusé.
	c3 := code()
	old := srv.now
	srv.now = func() int64 { return old() + appCodeLife + 1 }
	if st, _ := post(`{"code":"` + c3 + `","code_verifier":"` + verifier + `"}`); st != http.StatusUnauthorized {
		t.Errorf("code périmé : %d", st)
	}
	srv.now = old
	// Le jeton marche, la déconnexion le retire du serveur, et lui seul.
	token := out["token"].(string)
	other, _ := srv.st.NewAppPassword("alice", "autre", 1)
	if c, _, _ := apiGet(t, h, token, "/me"); c != 200 {
		t.Fatalf("/me : %d", c)
	}
	if c, _, _ := apiDo(t, h, token, "DELETE", "/token", nil); c != http.StatusNoContent {
		t.Errorf("déconnexion : %d", c)
	}
	if c, _, _ := apiGet(t, h, token, "/me"); c != http.StatusUnauthorized {
		t.Errorf("/me après déconnexion : %d", c)
	}
	if c, _, _ := apiGet(t, h, other, "/me"); c != 200 {
		t.Errorf("l'autre mot de passe d'appli a disparu : %d", c)
	}
}
