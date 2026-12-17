package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestLiveStateAndDuplicate(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice, bob, anon := browser{t, h, "alice"}, browser{t, h, "bob"}, browser{t, h, ""}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	alice.post(base+"/ajouter", url.Values{"amount": {"12,50"}, "what": {"Pizza"}, "payer": {id}, "for": {id}, "date": {"2026-01-05"}, "cat": {"-11"}})
	zero := int64(0)
	bills, _ := srv.st.Bills("maison", BillFilter{Deleted: &zero})

	// État : lu par la liste et les soldes, change après une écriture, et suit le niveau d'accès.
	state := func(b browser, path string) string { return b.do("GET", path, nil).Body.String() }
	s1 := state(alice, base+"/etat")
	wants(t, alice.page(base), `src="/static/live.js?v=`, `data-state="`+s1+`"`, `data-url="`+base+`/etat"`)
	wants(t, alice.page(base+"/soldes"), `data-state="`+s1+`"`)
	if strings.Contains(alice.page(base+"/ajouter"), "live.js") {
		t.Error("le script de rafraîchissement est sur un formulaire")
	}
	alice.post(base+"/ajouter", url.Values{"amount": {"3"}, "what": {"Pain"}, "payer": {id}, "for": {id}, "date": {"2026-01-06"}})
	if s2 := state(alice, base+"/etat"); s2 == s1 {
		t.Error("l'état n'a pas changé après une dépense")
	}
	if rec := bob.do("GET", base+"/etat", nil); rec.Code != 404 {
		t.Errorf("état d'un projet non partagé : code %d", rec.Code)
	}
	if rec := anon.do("GET", "/i/"+strings.Repeat("0", 32)+"/etat", nil); rec.Code != 404 {
		t.Errorf("état d'un lien inconnu : code %d", rec.Code)
	}
	alice.post(base+"/liens", url.Values{"member": {id}, "level": {"1"}})
	links, _ := srv.st.Links("maison")
	g := "/i/" + links[0].Token
	if rec := anon.do("GET", g+"/etat", nil); rec.Code != 200 || rec.Body.String() != state(alice, base+"/etat") {
		t.Errorf("état par un lien d'invité : code %d", rec.Code)
	}

	// Dupliquer : formulaire prérempli, date du jour, sans répétition ; la création reste le POST.
	wants(t, alice.page(base+"/d/"+itoa(bills[0].ID)), `href="`+base+`/ajouter?de=`+itoa(bills[0].ID)+`"`, "Dupliquer")
	body := alice.page(base + "/ajouter?de=" + itoa(bills[0].ID))
	wants(t, body, `value="12,5"`, `value="Pizza"`, `<option value="-11" selected>`, `name="for" value="`+id+`" checked`)
	wants(t, body, `name="date" type="date" value="1970-01-01"`)
	if strings.Contains(body, `<option value="d" selected>`) {
		t.Error("répétition copiée")
	}
	if rec := alice.do("GET", base+"/ajouter?de=99999", nil); rec.Code != 200 {
		t.Errorf("dépense inconnue à dupliquer : code %d", rec.Code)
	}
	// Un lien en lecture seule ne peut pas ouvrir le formulaire d'ajout, donc pas dupliquer.
	if rec := anon.do("GET", g+"/ajouter?de="+itoa(bills[0].ID), nil); rec.Code != 403 {
		t.Errorf("duplication par un lecteur : code %d", rec.Code)
	}
	if strings.Contains(anon.page(g+"/d/"+itoa(bills[0].ID)), "Dupliquer") {
		t.Error("lien Dupliquer offert à un lecteur")
	}
}
