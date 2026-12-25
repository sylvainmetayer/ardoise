package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// mcpDo envoie un message ; modern ajoute _meta et les en-têtes de la révision 2026-07-28.
func mcpDo(t *testing.T, srv *server, token, method string, params map[string]any, modern bool, headers ...string) (int, map[string]any) {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	if modern {
		params["_meta"] = map[string]any{mcpMeta + "protocolVersion": mcpModern, mcpMeta + "clientCapabilities": map[string]any{}}
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	req := httptest.NewRequest("POST", apiV1+"/mcp", strings.NewReader(string(body)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if modern {
		req.Header.Set("MCP-Protocol-Version", mcpModern)
		req.Header.Set("Mcp-Method", method)
		if n, ok := params["name"].(string); ok {
			req.Header.Set("Mcp-Name", n)
		}
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// mcpTool appelle un outil et rend son texte, et s'il a refusé.
func mcpTool(t *testing.T, srv *server, token, name string, args map[string]any) (map[string]any, string, bool) {
	t.Helper()
	code, out := mcpDo(t, srv, token, "tools/call", map[string]any{"name": name, "arguments": args}, true)
	res, ok := out["result"].(map[string]any)
	if code != 200 || !ok || res["resultType"] != "complete" {
		t.Fatalf("%s : %d %v", name, code, out)
	}
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	var obj map[string]any
	_ = json.Unmarshal([]byte(text), &obj)
	return obj, text, res["isError"].(bool)
}

func TestMCPProtocol(t *testing.T) {
	srv, _, _ := petiteSetup(t)
	pw, err := srv.st.NewAppPassword("alice", "assistant", 1)
	if err != nil {
		t.Fatal(err)
	}
	errCode := func(out map[string]any) float64 {
		e, _ := out["error"].(map[string]any)
		c, _ := e["code"].(float64)
		return c
	}
	if code, _ := mcpDo(t, srv, "", "tools/list", nil, true); code != 401 {
		t.Errorf("sans jeton : %d", code)
	}
	if code, _ := mcpDo(t, srv, pw, "tools/list", nil, true, "Origin", "https://ailleurs.example"); code != 403 {
		t.Errorf("page d'un autre site : %d", code)
	}
	if code, out := mcpDo(t, srv, pw, "server/discover", nil, true); code != 200 || out["result"].(map[string]any)["supportedVersions"] == nil {
		t.Errorf("découverte : %d %v", code, out)
	}
	if code, out := mcpDo(t, srv, pw, "tools/list", nil, true); code != 200 || len(out["result"].(map[string]any)["tools"].([]any)) != 4 {
		t.Errorf("outils : %d %v", code, out)
	}
	if code, out := mcpDo(t, srv, pw, "tools/list", nil, true, "Mcp-Method", "tools/call"); code != 400 || errCode(out) != -32020 {
		t.Errorf("en-tête qui ment : %d %v", code, out)
	}
	if code, out := mcpDo(t, srv, pw, "tools/list", nil, false, "MCP-Protocol-Version", "1900-01-01"); code != 400 || errCode(out) != -32022 {
		t.Errorf("version inconnue : %d %v", code, out)
	}
	if code, out := mcpDo(t, srv, pw, "tools/list", nil, false, "MCP-Protocol-Version", mcpModern); code != 400 || errCode(out) != -32602 {
		t.Errorf("sans _meta : %d %v", code, out)
	}
	if code, out := mcpDo(t, srv, pw, "prompts/list", nil, true); code != 404 || errCode(out) != -32601 {
		t.Errorf("méthode inconnue : %d %v", code, out)
	}
	// Un client d'avant 2026-07-28 commence par initialize, et ne reçoit jamais la version qui l'ignore.
	for asked, want := range map[string]string{"2025-06-18": "2025-06-18", "2024-11-05": "2025-11-25", mcpModern: "2025-11-25"} {
		code, out := mcpDo(t, srv, pw, "initialize", map[string]any{"protocolVersion": asked}, false)
		if code != 200 || out["result"].(map[string]any)["protocolVersion"] != want {
			t.Errorf("initialize %s : %d %v", asked, code, out)
		}
	}
	req := httptest.NewRequest("POST", apiV1+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	req.Header.Set("Authorization", "Bearer "+pw)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != 202 || rec.Body.Len() != 0 {
		t.Errorf("notification : %d %s", rec.Code, rec.Body)
	}
	req = httptest.NewRequest("GET", apiV1+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+pw)
	rec = httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != 405 {
		t.Errorf("GET : %d", rec.Code)
	}
}

func TestMCPTools(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	srv.now = func() int64 { return 1792000000 } // octobre 2026
	pw, _ := srv.st.NewAppPassword("alice", "assistant", 1)
	other, _ := srv.st.NewAppPassword("bob", "assistant", 1)
	add := map[string]any{"project_id": "maison", "what": "Pain", "amount": 9, "payer_id": ms[0].ID,
		"ower_ids": []int64{ms[0].ID, ms[1].ID, ms[2].ID}, "date": "2026-10-05"}
	if got, text, refused := mcpTool(t, srv, pw, "add_expense", add); refused || got["date"] != "2026-10-05" {
		t.Fatalf("ajout : %s", text)
	}
	got, text, _ := mcpTool(t, srv, pw, "get_project", map[string]any{"project_id": "maison"})
	if len(got["reimbursements"].([]any)) != 2 || !strings.Contains(text, `"balance":6`) || !strings.Contains(text, `"balance":-3`) {
		t.Errorf("soldes : %s", text)
	}
	if got, text, _ = mcpTool(t, srv, pw, "list_expenses", map[string]any{"project_id": "maison", "search": "pain"}); len(got["expenses"].([]any)) != 1 || got["more"] != false {
		t.Errorf("liste : %s", text)
	}
	if code, out := mcpDo(t, srv, pw, "tools/call", map[string]any{"name": "delete_project"}, true); code != 200 || !strings.Contains(out["error"].(map[string]any)["message"].(string), "Unknown tool") {
		t.Errorf("outil inconnu : %d %v", code, out)
	}
	if _, text, _ = mcpTool(t, srv, pw, "list_projects", nil); !strings.Contains(text, "Maison") {
		t.Errorf("projets : %s", text)
	}
	lines, err := srv.st.db.Query(`SELECT actor FROM journal WHERE action='add'`)
	if err != nil {
		t.Fatal(err)
	}
	if !lines.Next() {
		t.Error("l'ajout n'est pas au journal")
	}
	lines.Close()

	// Un lien d'invité en lecture lit, et ne saisit pas.
	if err := srv.st.NewLink("maison", "assistant", levelViewer, nil); err != nil {
		t.Fatal(err)
	}
	links, _ := srv.st.Links("maison")
	link := links[len(links)-1].Token
	if _, text, refused := mcpTool(t, srv, link, "get_project", map[string]any{"project_id": "maison"}); refused {
		t.Errorf("lecture par un lien : %s", text)
	}
	if _, text, refused := mcpTool(t, srv, link, "add_expense", add); !refused || text != "this token may only read this project" {
		t.Errorf("saisie par un lien en lecture : %s", text)
	}

	// Refus : le compte d'à côté, et les valeurs fausses. Rien n'est écrit.
	for _, name := range []string{"get_project", "list_expenses", "add_expense"} {
		args := map[string]any{"project_id": "maison"}
		if name == "add_expense" {
			args = add
		}
		if _, text, refused := mcpTool(t, srv, other, name, args); !refused || text != "project not found" {
			t.Errorf("%s par un autre compte : %s", name, text)
		}
	}
	for k, v := range map[string]any{"amount": -1, "payer_id": 999, "ower_ids": []int64{}, "date": "1999-12-31", "what": "", "inconnu": 1} {
		bad := map[string]any{}
		for a, b := range add {
			bad[a] = b
		}
		bad[k] = v
		if _, text, refused := mcpTool(t, srv, pw, "add_expense", bad); !refused {
			t.Errorf("%s=%v accepté : %s", k, v, text)
		}
	}
	if n := len(allBills(t, srv, "maison")); n != 1 {
		t.Errorf("%d dépenses, 1 attendue", n)
	}
}

// Un connecteur personnalisé de claude.ai envoie l'en-tête fixe saisi par la personne, sans OAuth : un mot de passe
// d'appli retiré depuis « Mon compte » ferme l'accès à l'appel suivant.
func TestMCPEnTeteFixe(t *testing.T) {
	srv, _, _ := petiteSetup(t)
	pw, _ := srv.st.NewAppPassword("alice", "claude.ai", 1)
	call := func(auth string) int {
		req := httptest.NewRequest("POST", apiV1+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("authorization", auth) // la valeur est celle que la personne a saisie, telle quelle
		rec := httptest.NewRecorder()
		srv.routes().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := call("Bearer " + pw); code != 200 {
		t.Fatalf("en-tête fixe : %d", code)
	}
	if code := call(pw); code != 401 { // sans le mot « Bearer », rien ne passe
		t.Errorf("sans schéma : %d", code)
	}
	pws, _ := srv.st.AppPasswords("alice")
	if err := srv.st.DeleteAppPassword("alice", pws[len(pws)-1].ID); err != nil {
		t.Fatal(err)
	}
	if code := call("Bearer " + pw); code != 401 {
		t.Errorf("jeton retiré : %d", code)
	}
}
