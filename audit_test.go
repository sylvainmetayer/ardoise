package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Les défauts trouvés à la relecture complète du 31/12/2026.

var champVu = regexp.MustCompile(`name="vu" value="(\d+)"`)

func vu(t *testing.T, page string) string {
	t.Helper()
	m := champVu.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("le formulaire ne dit pas quelle version il montre")
	}
	return m[1]
}

func seul(t *testing.T, srv *server) Bill {
	t.Helper()
	bills := allBills(t, srv, "maison")
	if len(bills) != 1 {
		t.Fatalf("%d dépenses, une attendue", len(bills))
	}
	return bills[0]
}

// Une page restée ouverte pendant qu'un autre téléphone change la dépense ne l'écrase pas sans le dire.
func TestStaleFormAsksFirst(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	clock := at("2026-12-15")
	srv.now = func() int64 { return clock }
	a := itoa(ms[0].ID)
	form := url.Values{"amount": {"10"}, "what": {"Pain"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "repeat": {"n"}}
	alice.post("/p/maison/ajouter", form)
	b := seul(t, srv)
	page := "/p/maison/d/" + itoa(b.ID)
	form.Set("vu", vu(t, alice.page(page)))

	clock += 60
	other := url.Values{"amount": {"12"}, "what": {"Pain et lait"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "repeat": {"n"}}
	alice.post(page, other)

	clock += 60
	form.Set("comment", "le mien")
	form.Set("amount", "") // une erreur corrigée entre-temps ne fait pas taire l'avertissement
	refused := alice.do("POST", page, form)
	if got := vu(t, refused.Body.String()); refused.Code != 422 || got != form.Get("vu") {
		t.Fatalf("après une erreur : code %d, version %s", refused.Code, got)
	}
	form.Set("amount", "10")
	rec := alice.do("POST", page, form)
	if rec.Code != http.StatusConflict {
		t.Fatalf("version dépassée : code %d", rec.Code)
	}
	wants(t, rec.Body.String(), "a changé pendant que tu l’avais ouverte", "Pain et lait", "le mien")
	if got := seul(t, srv); got.Amount != 12 || got.What != "Pain et lait" {
		t.Fatalf("écrasée sans prévenir : %v %q", got.Amount, got.What)
	}
	form.Set("vu", vu(t, rec.Body.String())) // enregistrée de nouveau, en le sachant
	alice.post(page, form)
	clock += 60
	alice.post(page, form) // double appui, ou réponse perdue : pas d'avertissement sur son propre changement
	if got := seul(t, srv); got.Amount != 10 || got.Comment != "le mien" {
		t.Fatalf("deuxième envoi : %v %q", got.Amount, got.Comment)
	}
}

// Le passage horaire donne la répétition à la dépense suivante : une page ouverte avant ne la reprend pas, sinon tout compte double.
func TestStaleFormDoesNotDoubleRepeat(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	clock := at("2026-12-15")
	srv.now = func() int64 { return clock }
	a := itoa(ms[0].ID)
	form := url.Values{"amount": {"700"}, "what": {"Loyer"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "repeat": {"m"}}
	alice.post("/p/maison/ajouter", form)
	old := seul(t, srv)
	page := "/p/maison/d/" + itoa(old.ID)
	form.Set("vu", vu(t, alice.page(page)))
	clock = at("2027-01-11")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	rec := alice.do("POST", page, form)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code %d", rec.Code)
	}
	wants(t, rec.Body.String(), `<option value="n" selected>`)

	// Par l'API de l'appli.
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	h, path := srv.routes(), "/projects/maison/bills/"+itoa(old.ID)
	if code, _, body := apiDo(t, h, pw, "PATCH", path, `{"repeat":"m"}`); code != http.StatusUnprocessableEntity {
		t.Errorf("répétition reprise par l'API : %d %s", code, body)
	}
	// Ce que l'appli envoie pour un mot sur une ancienne occurrence d'une série qui a une fin.
	if code, _, body := apiDo(t, h, pw, "PATCH", path, `{"comment":"payé","repeat":"n","repeat_until":""}`); code != 200 {
		t.Errorf("un autre champ : %d %s", code, body)
	}
	clock = at("2027-02-11")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if n := len(allBills(t, srv, "maison")); n != 3 {
		t.Errorf("%d loyers pour trois mois", n)
	}
}

// Restaurée des mois plus tard, une dépense répétée ne crée pas d'un coup tous les mois passés à la corbeille.
func TestRestoredRepeatStartsAgainToday(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	clock := at("2026-01-15")
	srv.now = func() int64 { return clock }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"20"}, "what": {"Abonnement"}, "payer": {a}, "for": {a}, "date": {"2026-01-10"}, "repeat": {"m"}})
	b := seul(t, srv)
	wants(t, alice.page("/p/maison/d/"+itoa(b.ID)), "à la corbeille, elle n’en crée plus de nouvelle")
	alice.post("/p/maison/d/"+itoa(b.ID)+"/supprimer", nil)
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	h, path := srv.routes(), "/projects/maison/bills/"+itoa(b.ID)
	clock = at("2026-06-15")
	if code, _, body := apiDo(t, h, pw, "PATCH", path, `{"deleted":false}`); code != 200 {
		t.Fatalf("restauration : %d %s", code, body)
	}
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	seul(t, srv)
	clock = at("2026-07-11")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if n := len(allBills(t, srv, "maison")); n != 2 {
		t.Errorf("%d dépenses après la reprise, deux attendues", n)
	}
}

// Quelqu'un sorti du partage : la dépense qui le compte est refusée, et la copie de ce qu'il a payé ne choisit personne à sa place.
func TestSomeoneLeftTheShare(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-12-15") }
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	form := url.Values{"amount": {"30"}, "what": {"Courses"}, "payer": {z}, "for": {a, z}, "date": {"2026-12-10"}, "repeat": {"m"}}
	alice.post("/p/maison/ajouter", form)
	id := itoa(seul(t, srv).ID)
	alice.post("/p/maison/membres", url.Values{"id": {z}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"0"}})
	wants(t, alice.page("/p/maison/repetees"), "N’est plus dans le partage, mais y reste compté : Zoé.")
	wants(t, alice.page("/p/maison/ajouter?de="+id), `<option value="" selected>Choisir…`)

	form.Set("payer", a)
	for name, f := range map[string]url.Values{
		"cochée":     form,
		"avec part":  {"amount": {"30"}, "what": {"x"}, "payer": {a}, "for": {a}, "split": {"montants"}, "part-" + a: {"10"}, "part-" + z: {"20"}, "date": {"2026-12-10"}},
		"un article": {"amount": {"30"}, "what": {"x"}, "payer": {a}, "for": {a}, "split": {"articles"}, "art-1": {"x"}, "artp-1": {"30"}, "artm-1": {a, z}, "date": {"2026-12-10"}},
	} {
		if rec := alice.do("POST", "/p/maison/ajouter", f); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s : personne sortie oubliée sans le dire (%d)", name, rec.Code)
		} else {
			wants(t, rec.Body.String(), "n’est plus dans le partage")
		}
	}
	// Cochée d'office là où la répartition ne la lit pas : rien à refuser.
	alice.post("/p/maison/ajouter", url.Values{"amount": {"30"}, "what": {"x"}, "payer": {a}, "for": {a, z}, "split": {"montants"}, "part-" + a: {"30"}, "date": {"2026-12-10"}})
	alice.post("/p/maison/ajouter", url.Values{"amount": {"30"}, "what": {"x"}, "payer": {a}, "for": {a, z}, "split": {"articles"}, "artp-1": {"30"}, "artm-1": {a}, "artm-2": {a, z}, "date": {"2026-12-10"}})
	form["for"] = []string{a}
	alice.post("/p/maison/ajouter", form)
	form["for"] = []string{a, z} // sur la dépense où elle figure déjà, elle reste
	alice.post("/p/maison/d/"+id, form)
}

// Une catégorie ou un moyen de paiement supprimé pendant la saisie n'est pas enregistré.
func TestUnknownLabelsAreDropped(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-12-15") }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"3"}, "what": {"x"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "cat": {"9999"}, "pm": {"9999"}})
	if b := seul(t, srv); b.CategoryID != 0 || b.PaymentModeID != 0 {
		t.Errorf("catégorie %d, moyen %d", b.CategoryID, b.PaymentModeID)
	}
}

// Un invité lit le nom des personnes dans le journal, pas celui de leur compte.
func TestGuestJournalHidesAccounts(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-12-15") }
	m := ms[0]
	m.Name = "Alix"
	if err := srv.st.SaveMember(&m); err != nil {
		t.Fatal(err)
	}
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"3"}, "what": {"x"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}})
	if err := srv.st.AddJournal("maison", srv.now(), "parti", "edit", "vieux", 0); err != nil {
		t.Fatal(err)
	}
	wants(t, alice.page("/p/maison/journal"), "alice", "parti")
	alice.post("/p/maison/liens", url.Values{"member": {itoa(ms[1].ID)}, "level": {"1"}})
	links, err := srv.st.Links("maison")
	if err != nil || len(links) != 1 {
		t.Fatal(links, err)
	}
	body := (browser{t, srv.routes(), ""}).page("/i/" + links[0].Token + "/journal")
	wants(t, body, "Alix", "quelqu’un du projet")
	if strings.Contains(body, "alice") || strings.Contains(body, "parti<") {
		t.Error("le lien d'invité montre un nom de compte")
	}
}
