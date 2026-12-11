package main

import "testing"

// Un serveur de démonstration ouvert à tous ne garde aucun fichier envoyé.
func TestNoPieces(t *testing.T) {
	srv, _ := setup(t)
	srv.noPieces = true
	if status, msg, err := srv.savePiece("p", 1, []byte("%PDF-1.4"), "a.pdf"); status != 403 || msg == "" || err != nil {
		t.Errorf("pièce acceptée : %d %q %v", status, msg, err)
	}
	if _, ok := en["Les pièces jointes sont désactivées sur ce serveur."]; !ok {
		t.Error("message non traduit")
	}
}
