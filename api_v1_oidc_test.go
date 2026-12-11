package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": idp.URL, "token_endpoint": idp.URL + "/token", "userinfo_endpoint": idp.URL + "/userinfo"})
		case "/token":
			r.ParseForm()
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
	code, out := post(`{"code":"bon","code_verifier":"v","redirect_uri":"app:/x","device":"Pixel"}`)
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
	username = ""
	if code, _ := post(`{"code":"bon","code_verifier":"v","redirect_uri":"app:/x"}`); code != http.StatusForbidden {
		t.Errorf("sans nom d'utilisateur : %d", code)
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
