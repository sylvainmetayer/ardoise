package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNextRepeatSkips(t *testing.T) {
	b := Bill{Timestamp: at("2026-12-10"), Repeat: "w", RepeatFreq: 1}
	for skip, want := range map[string]string{"": "2026-12-17", "2026-12-17": "2026-12-24", "2026-12-25": "2026-12-31", "2026-12-01": "2026-12-17"} {
		b.RepeatSkip = skip
		if next, ok := nextRepeat(b); !ok || next.Format("2006-01-02") != want {
			t.Errorf("sauté %q : %v, attendu %s", skip, next, want)
		}
	}
	for day, ok := range map[string]bool{"": true, "2026-12-17": true, "2100-12-31": true, "2101-01-01": false, "9999-12-31": false, "demain": false} {
		if validSkip(day) != ok {
			t.Errorf("validSkip(%q) : %v", day, !ok)
		}
	}
}

func TestRepeatSkipAndStop(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2026-12-15")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	form := url.Values{"amount": {"10"}, "what": {"Abonnement"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "repeat": {"w"}}
	alice.post("/p/maison/ajouter", form)
	id := itoa(allBills(t, srv, "maison")[0].ID)
	act := func(act, day string) string {
		return alice.post("/p/maison/d/"+id+"/repetition", url.Values{"act": {act}, "day": {day}})
	}
	wants(t, alice.page("/p/maison/repetees"), "17/12/2026", "Sauter la prochaine", "Arrêter")
	if loc := act("sauter", "2026-12-17"); !strings.HasSuffix(loc, "repeat-skipped") {
		t.Fatalf("saut : %q", loc)
	}
	act("sauter", "2026-12-17") // double clic : la suivante reste
	wants(t, alice.page("/p/maison/repetees"), "24/12/2026", "Date sautée : 17/12/2026", "Remettre la date sautée")

	// La date sautée ne crée rien, la suivante si, et la nouvelle porte une répétition sans saut.
	today = at("2026-12-25")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	var days []string
	for _, b := range allBills(t, srv, "maison") {
		days = append(days, time.Unix(b.Timestamp, 0).Format("2006-01-02"))
		if b.Repeat != "n" {
			id = itoa(b.ID)
			if b.RepeatSkip != "" {
				t.Errorf("le saut a suivi la nouvelle dépense : %q", b.RepeatSkip)
			}
		}
	}
	if len(days) != 2 || !strings.Contains(strings.Join(days, " "), "2026-12-24") {
		t.Fatalf("dépenses : %v", days)
	}
	// Remettre, puis changer le rythme : le saut s'efface.
	act("sauter", "2026-12-31")
	if loc := act("remettre", ""); !strings.HasSuffix(loc, "repeat-unskipped") {
		t.Errorf("remise : %q", loc)
	}
	act("sauter", "2026-12-31")
	form.Set("date", "2026-12-24")
	form.Set("what", "Autre nom")
	alice.post("/p/maison/d/"+id, form)
	if b, _ := srv.st.Bill("maison", mustInt(t, id)); b.RepeatSkip != "2026-12-31" {
		t.Errorf("un autre champ modifié a effacé le saut : %q", b.RepeatSkip)
	}
	form.Set("repeat", "m")
	alice.post("/p/maison/d/"+id, form)
	if b, _ := srv.st.Bill("maison", mustInt(t, id)); b.RepeatSkip != "" || b.Repeat != "m" {
		t.Errorf("rythme changé : %q %q", b.RepeatSkip, b.Repeat)
	}
	if loc := act("arreter", ""); !strings.HasSuffix(loc, "repeat-stopped") {
		t.Errorf("arrêt : %q", loc)
	}
	wants(t, alice.page("/p/maison/repetees"), "Aucune dépense répétée")
	if loc := act("sauter", "2027-01-24"); strings.Contains(loc, "ok=") {
		t.Errorf("une répétition arrêtée se saute : %q", loc)
	}
}

// Sortir un projet des archives ne crée pas les dépenses répétées manquées, et la prochaine garde sa date.
func TestUnarchiveSkipsMissedRepeats(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2026-01-31")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	add := func(what, date, repeat, until string) {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {what}, "payer": {a}, "for": {a}, "date": {date}, "repeat": {repeat}, "until": {until}})
	}
	add("Loyer", "2026-01-31", "m", "")
	add("Finie", "2026-01-30", "m", "2026-03-15")
	pw, err := srv.st.NewAppPassword("alice", "téléphone", today)
	if err != nil {
		t.Fatal(err)
	}
	phone := client{t: t, h: srv.routes(), user: "alice", pw: pw}
	unarchive := map[string]func(){
		"web": func() { alice.post("/p/maison/archiver", nil) },
		"Cospend": func() {
			phone.ok("PUT", "/ocs/v2.php/apps/cospend/api/v1/projects/maison", url.Values{"archivedTs": {"-1"}})
		},
	}
	days := func() string {
		if err := srv.runRepeats(); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, b := range allBills(t, srv, "maison") {
			out = append(out, b.What+" "+time.Unix(b.Timestamp, 0).Format("2006-01-02"))
		}
		sort.Strings(out)
		return strings.Join(out, ", ")
	}
	// Le jour même d'une échéance n'est pas manqué : elle se crée.
	for _, step := range []struct{ by, day, want string }{
		{"web", "2027-01-15", "Finie 2026-01-30, Loyer 2026-01-31"},
		{"Cospend", "2027-04-30", "Finie 2026-01-30, Loyer 2026-01-31, Loyer 2027-04-30"},
	} {
		alice.post("/p/maison/archiver", url.Values{"on": {"1"}})
		today = at(step.day)
		unarchive[step.by]()
		if p, _ := srv.st.Project("maison"); p.ArchivedTs != nil {
			t.Fatalf("%s : le projet est resté archivé", step.by)
		}
		if got := days(); got != step.want {
			t.Errorf("%s, le %s : %s ; attendu %s", step.by, step.day, got, step.want)
		}
	}
	today = at("2027-05-31")
	if got, want := days(), "Finie 2026-01-30, Loyer 2026-01-31, Loyer 2027-04-30, Loyer 2027-05-31"; got != want {
		t.Errorf("ensuite : %s ; attendu %s", got, want)
	}
}

// Les gestes ordinaires d'après ne font pas revenir les échéances manquées : changer le rythme, sauter puis remettre
// une date, sortir la dépense de la corbeille, reprendre le projet d'un fichier exporté.
func TestUnarchivedRepeatsStaySkipped(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2026-01-31")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	form := func(what, repeat, every string) url.Values {
		return url.Values{"amount": {"10"}, "what": {what}, "payer": {a}, "for": {a}, "date": {"2026-01-31"}, "repeat": {repeat}, "every": {every}}
	}
	ids := map[string]string{}
	for _, what := range []string{"Rythme", "Remise", "Corbeille"} {
		alice.post("/p/maison/ajouter", form(what, "m", "1"))
	}
	for _, b := range allBills(t, srv, "maison") {
		ids[b.What] = itoa(b.ID)
	}
	alice.post("/p/maison/d/"+ids["Corbeille"]+"/supprimer", nil)
	alice.post("/p/maison/archiver", url.Values{"on": {"1"}})
	today = at("2026-06-10")
	alice.post("/p/maison/archiver", nil)
	alice.post("/p/maison/corbeille/"+ids["Corbeille"]+"/restaurer", nil)
	moved := form("Rythme", "m", "2")
	moved.Set("date", "2026-01-30")
	alice.post("/p/maison/d/"+ids["Rythme"], moved)
	page := alice.page("/p/maison/repetees")
	if strings.Contains(page, "Date sautée") {
		t.Error("la page annonce une date sautée que personne n'a sautée")
	}
	alice.post("/p/maison/d/"+ids["Remise"]+"/repetition", url.Values{"act": {"sauter"}, "day": {"2026-06-30"}})
	alice.post("/p/maison/d/"+ids["Remise"]+"/repetition", url.Values{"act": {"remettre"}})
	for _, b := range allBills(t, srv, "maison") {
		if b.RepeatResume != "2026-06-10" || b.Repeat != "m" || b.RepeatSkip != "" {
			t.Errorf("%s : reprise %q, répétition %q, saut %q", b.What, b.RepeatResume, b.Repeat, b.RepeatSkip)
		}
	}
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if n := len(allBills(t, srv, "maison")); n != 3 {
		t.Errorf("%d dépenses ; attendu 3, aucune créée", n)
	}
	rec := alice.do("GET", "/p/maison/export.json", nil)
	if rec := alice.upload(rec.Body.Bytes()); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	for _, b := range allBills(t, srv, "maison-2") {
		if b.RepeatResume != "2026-06-10" {
			t.Errorf("%s reprise d'un fichier : reprise %q", b.What, b.RepeatResume)
		}
	}
}

func TestAPIRepeatSkip(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	h, a := srv.routes(), itoa(ms[0].ID)
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"x"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "repeat": {"w"}})
	path := "/projects/maison/bills/" + itoa(allBills(t, srv, "maison")[0].ID)
	if code, b, _ := apiDo(t, h, pw, "PATCH", path, `{"repeat_skip":"2026-12-17"}`); code != 200 || b["repeat_skip"] != "2026-12-17" {
		t.Errorf("saut : %d %v", code, b)
	}
	// Une date déjà derrière, ou une dépense qui ne se répète plus : refusé, pas gardé en silence.
	for _, body := range []string{`{"repeat_skip":"2026-12-10"}`, `{"repeat":"n","repeat_skip":"2026-12-17"}`} {
		if code, _, _ := apiDo(t, h, pw, "PATCH", path, body); code != 422 {
			t.Errorf("saut sans effet %s : %d", body, code)
		}
	}
	if code, _, _ := apiDo(t, h, pw, "PATCH", path, `{"repeat_skip":"9999-12-31"}`); code != 422 {
		t.Errorf("date démesurée : %d", code)
	}
	if code, b, _ := apiDo(t, h, pw, "PATCH", path, `{"repeat_skip":""}`); code != 200 || b["repeat_skip"] != nil {
		t.Errorf("remise : %d %v", code, b)
	}
}

func mustInt(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Un projet archivé, exporté puis repris d'un fichier, reste archivé : rien ne se rattrape.
func TestArchivedExportStaysArchived(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2026-01-31")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Loyer"}, "payer": {a}, "for": {a}, "date": {"2026-01-31"}, "repeat": {"m"}})
	alice.post("/p/maison/archiver", url.Values{"on": {"1"}})
	file := alice.do("GET", "/p/maison/export.json", nil).Body.Bytes()
	today = at("2026-06-10")
	if rec := alice.upload(file); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if n := len(allBills(t, srv, "maison-2")); n != 1 {
		t.Errorf("%d dépenses après la reprise ; attendu 1", n)
	}
	alice.post("/p/maison-2/archiver", nil)
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if n := len(allBills(t, srv, "maison-2")); n != 1 {
		t.Errorf("%d dépenses à la sortie des archives ; attendu 1", n)
	}
}

// À qui va chaque occurrence, jusqu'à quand, et une seule notification par série.
func TestRepeatedBillDetails(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	got := make(chan string, 10)
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	t.Cleanup(ts.Close)
	now := at("2026-12-10")
	srv.now, srv.ntfyURL = func() int64 { return now }, ts.URL
	srv.st.SetProjectNtfy("maison", true)
	until := "2026-12-17"
	for _, b := range []Bill{
		{What: "Pour tous", RepeatAllActive: 1, RepeatUntil: &until, TicketTotal: 42},
		{What: "Pour alice"},
	} {
		b.ProjectID, b.Amount, b.PayerID, b.Timestamp, b.Repeat, b.RepeatFreq = "maison", 10, ms[0].ID, now, "w", 1
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	yann := ms[2]
	yann.Activated = false
	if err := srv.st.SaveMember(&yann); err != nil {
		t.Fatal(err)
	}
	now = at("2026-12-31")
	run := func() {
		t.Helper()
		if err := srv.runRepeats(); err != nil {
			t.Fatal(err)
		}
	}
	run()
	seen, last := map[string]string{}, Bill{}
	bills := allBills(t, srv, "maison")
	slices.SortFunc(bills, func(a, b Bill) int { return int(a.Timestamp - b.Timestamp) })
	for _, b := range bills {
		if b.Timestamp == at("2026-12-10") {
			continue // la dépense de départ
		}
		who := ""
		for _, m := range ms {
			if slices.Contains(b.OwerIDs, m.ID) {
				who += " " + m.Name
			}
		}
		seen[b.What] += time.Unix(b.Timestamp, 0).Format("01-02") + who + " ; "
		if b.TicketTotal != 0 {
			t.Errorf("%s : total du ticket recopié, %v", b.What, b.TicketTotal)
		}
		last = b
	}
	// Le jour de fin compris, et seuls les membres actifs quand la dépense est pour tous.
	if seen["Pour tous"] != "12-17 alice Zoé ; " || seen["Pour alice"] != "12-17 alice ; 12-24 alice ; 12-31 alice ; " {
		t.Errorf("occurrences : %q", seen)
	}
	for range 2 { // une par série, pas une par occurrence
		select {
		case m := <-got:
			wants(t, m, "a répété")
		case <-time.After(2 * time.Second):
			t.Fatal("notification manquante")
		}
	}
	run() // plus rien à créer
	silent(t, got)
	// Mise à la corbeille entre la liste et la création : plus rien ne se répète.
	now = at("2027-01-31")
	trashed := last
	trashed.Deleted = 1
	if err := srv.st.SaveBill(&trashed, last.OwerIDs); err != nil {
		t.Fatal(err)
	}
	if n, err := srv.repeatBill(last, 10); n != 0 || err != nil {
		t.Errorf("dépense à la corbeille répétée : %d, %v", n, err)
	}
}
