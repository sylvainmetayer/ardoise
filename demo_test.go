package main

import (
	"net/url"
	"testing"
)

// Un serveur de démonstration ouvert à tous ne garde aucun fichier envoyé : ni pièce jointe, ni import.
func TestDemo(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.demo = "Remote-User", true
	if status, msg, err := srv.savePiece("p", 1, []byte("%PDF-1.4"), "a.pdf"); status != 403 || err != nil {
		t.Errorf("pièce acceptée : %d %q %v", status, msg, err)
	} else if _, ok := en[msg]; !ok {
		t.Errorf("message non traduit : %q", msg)
	}
	alice := browser{t, srv.routes(), "alice"}
	if rec := alice.do("POST", "/projets/importer", url.Values{}); rec.Code != 403 {
		t.Errorf("import : code %d", rec.Code)
	}
	if ids, _ := srv.st.ProjectIDsOf("alice"); len(ids) != 0 {
		t.Errorf("projet créé par l'import : %v", ids)
	}
}
