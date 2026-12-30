package main

// Suivi (journal, corbeille, statistiques, export), partages, compte et notifications.

import (
	"encoding/csv"
	"errors"
	"html"
	"html/template"
	"log"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"rsc.io/qr"
)

func billLine(b Bill) string { return b.What + ", " + money(b.Amount) }

// Ce que le journal affiche et ce que ntfy envoie, par action. La notification ne porte ni
// montant ni libellé : elle s'affiche sur un écran verrouillé.
var actions = map[string][2]string{
	"add":     {"a ajouté", "%s a ajouté une dépense dans %s"},
	"edit":    {"a modifié", "%s a modifié une dépense dans %s"},
	"trash":   {"a mis à la corbeille", "%s a mis une dépense à la corbeille dans %s"},
	"restore": {"a restauré", "%s a restauré une dépense dans %s"},
	"delete":  {"a supprimé pour de bon", "%s a supprimé une dépense dans %s"},
	"settle":  {"a noté le remboursement", "%s a noté un remboursement dans %s"},
	"repeat":  {"a répété", "%s a répété une dépense dans %s"},
	"moveout": {"a déplacé vers un autre projet", "%s a déplacé une dépense hors de %s"},
	"movein":  {"a reçu d’un autre projet", "%s a déplacé une dépense vers %s"},
	"attach":  {"a joint une pièce", ""},
	"detach":  {"a retiré la pièce", ""},
	"empty":   {"a vidé la corbeille", ""},
	"member":  {"a modifié la personne", ""},
	"share":   {"a changé les partages", ""},
	// Un lien d'invité s'écrivait « share » : les anciennes lignes gardent leur phrase.
	"linkadd": {"a créé le lien d’invité", ""},
	"linkdel": {"a retiré le lien d’invité", ""},
}

// record écrit le journal et, si le projet le demande, prévient par ntfy. Une panne ici ne doit
// pas faire échouer l'action déjà enregistrée.
func (s *server) record(p *Project, actor, action, what string, bill int64, notify bool) {
	if err := s.st.AddJournal(p.ID, s.now(), actor, action, what, bill); err != nil {
		log.Printf("journal : %v", err)
	}
	if notify {
		s.notify(p, actor, action)
	}
}

func (s *server) notify(p *Project, actor, action string) {
	if actions[action][1] != "" {
		s.push(p, page{Lang: s.ntfyLang}.Tf(actions[action][1], actor, p.Name))
	}
}

// ntfyOn : le serveur a un sujet ntfy et le projet a demandé les notifications.
func (s *server) ntfyOn(p *Project) bool {
	on, err := s.st.ProjectNtfy(p.ID)
	return s.ntfyURL != "" && err == nil && on
}

func (s *server) push(p *Project, text string) {
	if !s.ntfyOn(p) {
		return
	}
	// shortcut: notifications en français seulement, le sujet ntfy est commun à tout le foyer.
	click := s.publicURL + "/p/" + url.PathEscape(p.ID)
	go func() {
		req, err := http.NewRequest("POST", s.ntfyURL, strings.NewReader(text))
		if err != nil {
			log.Printf("ntfy : %v", err)
			return
		}
		req.Header.Set("Title", "Ardoise")
		if s.publicURL != "" {
			req.Header.Set("Click", click)
		}
		// Un bouton de la notification ouvre le projet dans l'appli Android ; sans l'appli, il ne fait rien.
		req.Header.Set("Actions", "view, Appli, dev.sylvain.ardoise:/p/"+url.PathEscape(p.ID))
		if s.ntfyToken != "" {
			req.Header.Set("Authorization", "Bearer "+s.ntfyToken)
		}
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			log.Printf("ntfy : envoi impossible")
			return
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			log.Printf("ntfy : réponse %d", resp.StatusCode)
		}
	}()
}

// budgetPct : la part du plafond dépensée, bornée à 100. La même règle pour la page des stats et pour l'alerte,
// qui part donc exactement quand la page affiche 80 ou 100 %. Un plafond à zéro est atteint à la moindre dépense.
func budgetPct(spent, limit float64) int {
	switch {
	case spent < cent:
		return 0
	case limit < cent:
		return 100
	}
	return int(min((spent+cent)/limit*100, 100)) // la tolérance d'arrondi des montants : 79,999… ne reste pas à 79
}

// checkBudget prévient, une fois par seuil (80 et 100 %) et par mois, quand la dépense b fait franchir
// le plafond mensuel de sa catégorie. Une panne ici ne fait pas échouer l'action déjà enregistrée.
func (s *server) checkBudget(p *Project, b Bill) {
	now := time.Unix(s.now(), 0)
	if t := time.Unix(b.Timestamp, 0); b.Deleted != 0 || t.Year() != now.Year() || t.Month() != now.Month() || !s.ntfyOn(p) {
		return
	}
	caps, err := s.st.Budgets(p.ID)
	limit, ok := caps[b.CategoryID]
	if err != nil || !ok {
		return
	}
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	spent, err := s.st.Spent(p.ID, b.CategoryID, start.Unix(), start.AddDate(0, 1, 0).Unix())
	if err != nil {
		log.Printf("budget : %v", err)
		return
	}
	level := 0
	switch pct := budgetPct(spent, limit); {
	case pct >= 100:
		level = 100
	case pct >= 80:
		level = 80
	default:
		return
	}
	if fresh, err := s.st.MarkBudget(p.ID, b.CategoryID, now.Format("2006-01"), level); err != nil || !fresh {
		return
	}
	cats, err := s.st.Labels(p.ID, "categories", "a")
	if err != nil {
		return
	}
	for _, l := range cats {
		if l.ID == b.CategoryID && l.Name != nil {
			s.push(p, page{Lang: s.ntfyLang}.Tf("Catégorie « %s » : %d %% du plafond du mois atteint (%s sur %s) dans %s", *l.Name, level, money(spent), money(limit), p.Name))
		}
	}
}

// linkActor nomme l'invité d'un lien comme le fait le web : la personne rattachée au lien, sinon son libellé,
// sinon « invité ». Le journal le traduit à l'affichage (« Nom (invité) »).
func (s *server) linkActor(sh Share) (string, error) {
	mid, err := s.st.LinkMember(sh.ID)
	if err != nil {
		return "", err
	}
	if mid != nil {
		if m, err := s.st.Member(sh.ProjectID, *mid); err == nil {
			return m.Name + " (invité)", nil
		} else if !errors.Is(err, errNotFound) {
			return "", err
		}
	}
	if sh.Label != nil && strings.TrimSpace(*sh.Label) != "" {
		return strings.TrimSpace(*sh.Label) + " (invité)", nil
	}
	return "invité", nil
}

// recordAPI journalise une action venue de l'API Cospend (MoneyBuster).
func (s *server) recordAPI(c pctx, action string, b Bill) {
	p, err := s.st.Project(c.pid)
	if err != nil {
		return
	}
	actor := c.uid
	if actor == "" {
		actor = c.actor
	}
	s.record(&p, actor, action, billLine(b), b.ID, !(action == "edit" && s.quietEdit(p.ID, actor)))
	if action == "add" || action == "edit" {
		s.checkBudget(&p, b)
	}
}

func (s *server) webSetLang(w http.ResponseWriter, r *http.Request, c wctx) error {
	if v := r.PostFormValue("lang"); v == "fr" || v == "en" {
		http.SetCookie(w, &http.Cookie{Name: "lang", Value: v, Path: "/", MaxAge: 365 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	if c.page.Base == "" {
		return seeOther(w, r, "/compte")
	}
	return seeOther(w, r, c.page.Base+"/reglages")
}

// --- Journal

const journalShown = 200 // les dernières actions montrées, sur le site et par l'API

func (s *server) webJournal(w http.ResponseWriter, r *http.Request, c wctx) error {
	entries, err := s.st.Journal(c.page.P.ID, journalShown)
	if err != nil {
		return err
	}
	type row struct{ When, Actor, Did, What string }
	data := struct {
		page
		Rows []row
	}{page: c.page}
	data.Title, data.Tab, data.Sub = c.page.T("Journal"), "reglages", true
	for _, e := range entries {
		data.Rows = append(data.Rows, row{time.Unix(e.Ts, 0).Format("02/01/2006 15:04"), c.page.journalActor(e.Actor, c.members), c.page.T(actions[e.Action][0]), e.What})
	}
	return s.render(w, http.StatusOK, "journal.html", data)
}

// journalActor : « invité » est écrit en français dans le journal, traduit ici.
// Un invité voit le nom des personnes, jamais celui de leur compte, comme sur la page Personnes.
func (p page) journalActor(actor string, members []Member) string {
	if actor == "invité" {
		return p.T("invité")
	}
	if name, ok := strings.CutSuffix(actor, " (invité)"); ok {
		return name + " (" + p.T("invité") + ")"
	}
	if p.Guest && actor != "Ardoise" {
		for _, m := range members {
			if m.UserID != nil && *m.UserID == actor {
				return m.Name
			}
		}
		return p.T("quelqu’un du projet")
	}
	return actor
}

// historyRow : une ligne de l'historique d'une dépense, sur sa page.
type historyRow struct{ When, Actor, Did, What string }

// billHistory rend les lignes de la dépense et dit si la première est sa naissance (ajout, répétition, remboursement, arrivée d'un autre projet).
// Même droit de lecture que la page Journal, dont elle reprend les lignes.
func (s *server) billHistory(c wctx, billID int64) (rows []historyRow, born bool, err error) {
	entries, err := s.st.BillJournal(c.page.P.ID, billID)
	for _, e := range entries {
		rows = append(rows, historyRow{time.Unix(e.Ts, 0).Format("02/01/2006 15:04"), c.page.journalActor(e.Actor, c.members), c.page.T(actions[e.Action][0]), e.What})
	}
	return rows, bornIn(entries), err
}

func bornIn(entries []JournalEntry) bool {
	return len(entries) > 0 && slices.Contains([]string{"add", "repeat", "settle", "movein"}, entries[0].Action)
}

// --- Corbeille

func (s *server) webTrash(w http.ResponseWriter, r *http.Request, c wctx) error {
	one := int64(1)
	bills, err := s.st.Bills(c.page.P.ID, BillFilter{Deleted: &one, Reverse: true})
	if err != nil {
		return err
	}
	type row struct {
		ID         int64
		What, Date string
		Amount     float64
	}
	data := struct {
		page
		Rows []row
	}{page: c.page}
	data.Title, data.Tab, data.Sub = c.page.T("Corbeille"), "reglages", true
	for _, b := range bills {
		data.Rows = append(data.Rows, row{b.ID, b.What, time.Unix(b.Timestamp, 0).Format("02/01/2006"), b.Amount})
	}
	return s.render(w, http.StatusOK, "corbeille.html", data)
}

func (s *server) trashed(w http.ResponseWriter, r *http.Request, c wctx) (*Bill, error) {
	b, err := s.st.Bill(c.page.P.ID, pathID(r, "bid"))
	if err == nil && b.Deleted == 0 {
		err = errNotFound
	}
	if err == errNotFound {
		s.errorPage(w, c.page, http.StatusNotFound, "Dépense introuvable", "Cette dépense n’est pas dans la corbeille.")
	}
	return &b, err
}

func (s *server) webRestoreBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	defer s.lockBills(r)()
	b, err := s.trashed(w, r, c)
	if err == errNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	b.Deleted, b.LastChanged = 0, s.now()
	if err := s.st.SaveBill(b, nil); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "restore", billLine(*b), b.ID, true)
	s.checkBudget(c.page.P, *b) // une dépense restaurée recompte dans le mois
	return done(w, r, c.page.Base+"/corbeille", "restored")
}

func (s *server) webPurgeBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	if c.page.Guest {
		s.errorPage(w, c.page, http.StatusForbidden, "Suppression impossible", "Un lien d’invité peut mettre une dépense à la corbeille et la restaurer, pas la supprimer pour de bon.")
		return nil
	}
	if c.page.P.DeletionDisabled {
		s.errorPage(w, c.page, http.StatusForbidden, "Suppression désactivée", "Ce projet n’autorise pas la suppression des dépenses.")
		return nil
	}
	defer s.lockBills(r)()
	b, err := s.trashed(w, r, c)
	if err == errNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.st.DeleteBill(c.page.P.ID, b.ID, s.now()); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "delete", billLine(*b), b.ID, true)
	return done(w, r, c.page.Base+"/corbeille", "purged")
}

func (s *server) webEmptyTrash(w http.ResponseWriter, r *http.Request, c wctx) error {
	if c.page.P.DeletionDisabled {
		s.errorPage(w, c.page, http.StatusForbidden, "Suppression désactivée", "Ce projet n’autorise pas la suppression des dépenses.")
		return nil
	}
	if err := s.st.EmptyTrash(c.page.P.ID, s.now()); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "empty", "", 0, false)
	return done(w, r, c.page.Base+"/corbeille", "emptied")
}

// --- Export

// csvCell désamorce une cellule qu'un tableur prendrait pour une formule.
func csvCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func (s *server) webExport(w http.ResponseWriter, r *http.Request, c wctx) error {
	pid, zero := c.page.P.ID, int64(0)
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero})
	if err != nil {
		return err
	}
	names := map[string]map[int64]string{"members": {}, "categories": {categoryReimburse: c.page.T("Remboursement")}, "payment_modes": {}}
	for _, m := range c.members {
		names["members"][m.ID] = m.Name
	}
	for _, table := range []string{"categories", "payment_modes"} {
		labels, err := s.st.Labels(pid, table, "a")
		if err != nil {
			return err
		}
		for _, l := range labels {
			if l.Name != nil {
				names[table][l.ID] = *l.Name
			}
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ardoise-`+slug(pid)+`.csv"`)
	out := csv.NewWriter(w)
	head := []string{"Date", "Libellé", "Montant", "Payé par", "Pour", "Catégorie", "Moyen de paiement", "Commentaire"}
	for i := range head {
		head[i] = c.page.T(head[i])
	}
	out.Write(head)
	for _, b := range bills {
		var owers []string
		for _, id := range b.OwerIDs {
			owers = append(owers, names["members"][id])
		}
		out.Write([]string{time.Unix(b.Timestamp, 0).Format("2006-01-02"), csvCell(b.What), strconv.FormatFloat(b.Amount, 'f', 2, 64),
			csvCell(names["members"][b.PayerID]), csvCell(strings.Join(owers, ", ")), csvCell(names["categories"][b.CategoryID]),
			csvCell(names["payment_modes"][b.PaymentModeID]), csvCell(b.Comment)})
	}
	out.Flush()
	return out.Error()
}

// --- Statistiques

type statRow struct {
	Label, Icon  string
	URL          string // la liste des dépenses de cette ligne, quand elle existe
	Amount, Part float64
	Usual        float64 // la moyenne des mois d'avant, quand la période est un mois
	Prev         float64 // la même ligne un an plus tôt, quand la période est une année
	Pct          int     // largeur de la barre, sur 100 : la même base que la part écrite à côté
}

func statRows(totals map[string]float64, order []string) []statRow {
	var sum float64
	for _, v := range totals {
		sum += v
	}
	rows := make([]statRow, 0, len(order))
	for _, k := range order {
		if v := totals[k]; math.Abs(v) >= cent {
			// Une dépense négative venue de l'API peut annuler le total : la barre reste entre 0 et 100.
			part := 0.0
			if sum > 0 {
				part = max(0, min(v/sum*100, 100))
			}
			rows = append(rows, statRow{Label: k, Amount: v, Part: part, Pct: int(part + 0.5)})
		}
	}
	return rows
}

// statCol : une colonne du graphique, un mois ou une année, qui ouvre les stats de cette période.
type statCol struct {
	Name, Short, URL string
	Total, Prev      float64 // Prev : le même mois un an plus tôt, rempli pour le bilan d'une année
	Idx              int     // année*12 + mois
	Pct              int     // hauteur sur 100, par rapport à la plus haute
	On               bool    // dans la période affichée
}

// monthTitle : « octobre 2026 ».
func monthTitle(pg page, t time.Time) string {
	if pg.Lang == "en" {
		return t.Format("January 2006")
	}
	return months[t.Month()-1] + " " + strconv.Itoa(t.Year())
}

// statCols range les dépenses, hors remboursements, en douze mois autour de la période, ou par année quand elle est
// plus longue. Les mois d'à côté restent visibles, pour situer la période et passer de l'un à l'autre.
func statCols(pg page, bills []Bill, from, to, now time.Time, link func(url.Values) string) (cols []statCol, byYear bool) {
	index := func(t time.Time) int { return t.Year()*12 + int(t.Month()) - 1 }
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }
	totals, perYear := map[int]float64{}, map[int]float64{}
	first, last := 0, 0
	for _, b := range bills {
		if b.CategoryID == categoryReimburse {
			continue
		}
		t := time.Unix(b.Timestamp, 0)
		if i := index(t); len(totals) == 0 {
			first, last = i, i
		} else {
			first, last = min(first, i), max(last, i)
		}
		totals[index(t)] += b.Amount
		perYear[t.Year()] += b.Amount
	}
	if len(totals) == 0 {
		return nil, false
	}
	a, z, cur := index(from), index(to), index(now)
	if z-a >= 12 { // « tout le projet » n'a pas de bornes : ce sont celles des dépenses
		a, z = max(a, first), min(z, last)
	}
	start := a
	switch {
	case z-a >= 12:
		// shortcut: les douze dernières années seulement, en montrer plus si un projet dépasse douze ans
		years := min(z/12-first/12+1, 12)
		for y := z/12 - years + 1; y <= z/12; y++ {
			v := url.Values{"periode": {strconv.Itoa(y)}}
			if y == now.Year() {
				v.Set("periode", "annee")
			} else if y > now.Year() {
				v = url.Values{"periode": {"dates"}, "du": {day(y, 1, 1).Format("2006-01-02")}, "au": {day(y, 12, 31).Format("2006-01-02")}}
			}
			name := strconv.Itoa(y)
			short := name
			if years > 7 {
				short = "’" + name[2:] // quatre chiffres débordent sur un téléphone
			}
			cols = append(cols, statCol{Name: name, Short: short, URL: link(v), Total: perYear[y], On: y >= a/12 && y <= z/12})
		}
		byYear = true
	case a >= cur-11 && z <= cur:
		start = cur - 11
	case a/12 == z/12:
		start = a / 12 * 12
	}
	for i := start; !byYear && i < start+12; i++ {
		t := day(i/12, time.Month(i%12+1), 1)
		name := monthTitle(pg, t)
		_, size := utf8.DecodeRuneInString(name)
		cols = append(cols, statCol{Name: name, Short: strings.ToUpper(name[:size]), Total: totals[i], Idx: i, On: i >= a && i <= z,
			URL: link(url.Values{"periode": {"dates"}, "du": {t.Format("2006-01-02")}, "au": {t.AddDate(0, 1, -1).Format("2006-01-02")}})})
	}
	var top float64
	for _, c := range cols {
		top = max(top, c.Total)
	}
	for i := range cols {
		if cols[i].Total >= cent {
			cols[i].Pct = max(1, int(cols[i].Total/top*100+0.5))
		}
	}
	return cols, byYear
}

// usualMonth : la moyenne par mois, et par catégorie, des mois entiers qui précèdent month : six au plus, trois au moins
// (sinon n vaut 0). Le premier mois du projet, souvent entamé, n'en est pas. Les remboursements ne comptent pas.
func usualMonth(bills []Bill, month time.Time) (byCat map[int64]float64, total float64, n int) {
	index := func(t time.Time) int { return t.Year()*12 + int(t.Month()) }
	last, first := index(month), math.MaxInt
	for _, b := range bills {
		if b.CategoryID != categoryReimburse {
			first = min(first, index(time.Unix(b.Timestamp, 0)))
		}
	}
	if n = min(6, last-first-1); first == math.MaxInt || n < 3 {
		return nil, 0, 0
	}
	byCat = map[int64]float64{}
	for _, b := range bills {
		if i := index(time.Unix(b.Timestamp, 0)); b.CategoryID != categoryReimburse && i < last && i >= last-n {
			byCat[b.CategoryID] += b.Amount
			total += b.Amount
		}
	}
	// La somme au centime puis divisée, comme l'appli : sinon un demi-centime tombe d'un côté ou de l'autre.
	mean := func(sum float64) float64 { return math.Round(sum*100) / 100 / float64(n) }
	for id, sum := range byCat {
		byCat[id] = mean(sum)
	}
	return byCat, mean(total), n
}

// statShare : « sa part » d'une personne, « payé moins solde » au centime, avec l'arrondi des soldes (comme l'appli).
func statShare(paid, owed float64) float64 {
	return (math.Round(paid*100) - float64(balanceCents(paid-owed))) / 100
}

// budgetStat : le plafond d'une catégorie et ce qui en est dépensé ce mois-ci.
type budgetStat struct {
	Label      string
	Spent, Cap float64
	Pct        int // borné à 100
	Over       bool
	Note       string
	Next       string // ce que les répétitions ajouteront encore ce mois-ci
}

type budgetRow struct {
	ID                 int64
	Name, Value, Error string
}

func (s *server) budgetRows(pid string) ([]budgetRow, error) {
	cats, err := s.st.Labels(pid, "categories", "a")
	if err != nil {
		return nil, err
	}
	caps, err := s.st.Budgets(pid)
	if err != nil {
		return nil, err
	}
	var rows []budgetRow
	for _, l := range cats {
		if l.Name == nil {
			continue
		}
		r := budgetRow{ID: l.ID, Name: *l.Name}
		if a, ok := caps[l.ID]; ok {
			r.Value = strconv.FormatFloat(a, 'f', -1, 64)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func (s *server) webSetBudgets(w http.ResponseWriter, r *http.Request, c wctx) error {
	rows, err := s.budgetRows(c.page.P.ID)
	if err != nil {
		return err
	}
	var ids []int64
	caps, bad := map[int64]float64{}, false
	for i := range rows {
		ids = append(ids, rows[i].ID)
		rows[i].Value = strings.TrimSpace(r.PostFormValue("budget-" + strconv.FormatInt(rows[i].ID, 10)))
		if rows[i].Value == "" {
			continue
		}
		if a, ok := parseAmount(rows[i].Value); ok && a >= 0 {
			caps[rows[i].ID] = a
		} else {
			rows[i].Error, bad = c.page.T("Écris un montant en euros, zéro ou plus, ou laisse vide."), true
		}
	}
	if bad {
		c.budgets = rows
		return s.settingsPage(w, c, "plafonds", http.StatusUnprocessableEntity, c.page.T("Les plafonds ne sont pas enregistrés : corrige les champs signalés."))
	}
	if err := s.st.SetBudgets(c.page.P.ID, ids, caps); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages/plafonds", "budgets")
}

func byAmount(totals map[string]float64) []string {
	keys := make([]string, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if totals[keys[i]] != totals[keys[j]] {
			return totals[keys[i]] > totals[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

func (s *server) webStats(w http.ResponseWriter, r *http.Request, c wctx) error {
	pid, zero, now := c.page.P.ID, int64(0), time.Unix(s.now(), 0)
	q := r.URL.Query()
	period := q.Get("periode")
	from := time.Date(now.Year(), now.Month()-11, 1, 0, 0, 0, 0, time.Local) // douze mois civils, celui-ci compris : ceux du graphique
	to := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.Local).Add(-time.Second)
	year := 0 // la période est une année civile : le bilan la compare à la même période un an plus tôt (#28)
	switch period {
	case "mois":
		from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	case "annee":
		from, year = time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.Local), now.Year()
	case "tout":
		from, to = time.Unix(0, 0), time.Unix(1<<40, 0) // les dépenses datées dans le futur comptent, comme dans les soldes
	case "dates":
		a, errA := time.ParseInLocation("2006-01-02", q.Get("du"), time.Local)
		b, errB := time.ParseInLocation("2006-01-02", q.Get("au"), time.Local)
		if errA != nil || errB != nil || b.Before(a) {
			period = "12m"
			break
		}
		from, to = a, b.AddDate(0, 0, 1).Add(-time.Second)
	default:
		// Une année passée, écrite en quatre chiffres : du 1er janvier au 31 décembre.
		if y, err := strconv.Atoi(period); err == nil && len(period) == 4 && y >= 1970 && y < now.Year() {
			from, year = time.Date(y, 1, 1, 0, 0, 0, 0, time.Local), y
			to = from.AddDate(1, 0, 0).Add(-time.Second)
		} else {
			period = "12m"
		}
	}
	prevFrom, prevTo := from.AddDate(-1, 0, 0), to.AddDate(-1, 0, 0)
	if prevTo.Month() != to.Month() { // un 29 février : l'an passé s'arrête au 28, pas au 1er mars
		prevTo = prevTo.AddDate(0, 0, -1)
	}
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero})
	if err != nil {
		return err
	}
	labels, icons := map[string]map[int64]string{}, map[string]string{}
	for _, table := range []string{"categories", "payment_modes"} {
		labels[table] = map[int64]string{}
		ls, err := s.st.Labels(pid, table, "a")
		if err != nil {
			return err
		}
		for _, l := range ls {
			if l.Name != nil {
				labels[table][l.ID] = *l.Name
				if l.Icon != nil {
					icons[table+*l.Name] = *l.Icon
				}
			}
		}
	}
	idx := map[int64]Member{}
	for _, m := range c.members {
		idx[m.ID] = m
	}
	none := c.page.T("Sans catégorie")
	// ?cat= : toute la page pour une seule catégorie. Une catégorie inconnue ou sans dépense est ignorée.
	var choices []option
	catQ, catName := "", ""
	used := map[int64]bool{}
	for _, b := range bills {
		if b.CategoryID != categoryReimburse {
			if labels["categories"][b.CategoryID] == "" {
				used[0] = true
			} else {
				used[b.CategoryID] = true
			}
		}
	}
	all, keep := bills, func(int64) bool { return true } // all : l'habitude se compte depuis le début du projet, pas de la catégorie
	for id := range used {
		o := option{strconv.FormatInt(id, 10), labels["categories"][id]}
		if id == 0 {
			o = option{"none", none}
		}
		choices = append(choices, o)
		if o.Value == q.Get("cat") {
			catQ, catName = o.Value, o.Label
			keep = func(cat int64) bool { // « sans » compte aussi les catégories disparues
				return cat == id || id == 0 && cat != categoryReimburse && labels["categories"][cat] == ""
			}
			bills = slices.DeleteFunc(slices.Clone(all), func(b Bill) bool { return !keep(b.CategoryID) })
		}
	}
	sort.Slice(choices, func(i, j int) bool {
		a, b := choices[i], choices[j]
		return a.Value != "none" && (b.Value == "none" || fold(a.Label) < fold(b.Label) || fold(a.Label) == fold(b.Label) && a.Value < b.Value)
	})
	paid, owed := map[int64]float64{}, map[int64]float64{}
	// share répartit une dépense entre ses débiteurs, au poids de chacun.
	share := func(b Bill, into map[int64]float64) {
		var weights float64
		for _, id := range b.OwerIDs {
			if m, ok := idx[id]; ok {
				weights += weightOf(m)
			}
		}
		for _, id := range b.OwerIDs {
			if m, ok := idx[id]; ok {
				into[id] += b.Amount * weightOf(m) / weights
			}
		}
	}
	catIDs := map[string]map[int64]bool{}                                                     // les catégories qui portent un même nom : la ligne ne mène à la liste que s'il n'y en a qu'une
	byCat, byPM, thisMonth := map[string]float64{}, map[string]float64{}, map[int64]float64{} // thisMonth : par catégorie, pour les plafonds
	var total, prevTotal float64
	prevMonth, prevPaid, prevOwed := map[int]float64{}, map[int64]float64{}, map[int64]float64{}
	prevCat, years := map[string]float64{}, map[int]bool{year: year != 0 && year < now.Year()} // l'année demandée reste dans la liste, même vide
	var top []Bill
	count := 0
	for _, b := range bills { // triées par date croissante
		t := time.Unix(b.Timestamp, 0)
		// Un remboursement déplace de l'argent, il n'est pas une dépense.
		if b.CategoryID == categoryReimburse {
			continue
		}
		if t.Year() < now.Year() {
			years[t.Year()] = true
		}
		if t.Year() == now.Year() && t.Month() == now.Month() {
			thisMonth[b.CategoryID] += b.Amount
		}
		if year != 0 && !t.Before(prevFrom) && !t.After(prevTo) {
			cat := labels["categories"][b.CategoryID]
			if cat == "" {
				cat = none
			}
			prevTotal += b.Amount
			prevCat[cat] += b.Amount
			prevMonth[t.Year()*12+int(t.Month())-1] += b.Amount
			prevPaid[b.PayerID] += b.Amount
			share(b, prevOwed)
		}
		if t.Before(from) || t.After(to) {
			continue
		}
		count++
		top = append(top, b)
		total += b.Amount
		paid[b.PayerID] += b.Amount
		share(b, owed)
		cat := labels["categories"][b.CategoryID]
		if cat == "" {
			cat = none
		}
		byCat[cat] += b.Amount
		if catIDs[cat] == nil {
			catIDs[cat] = map[int64]bool{}
		}
		catIDs[cat][b.CategoryID] = true
		pm := labels["payment_modes"][b.PaymentModeID]
		if pm == "" {
			pm = c.page.T("Non précisé")
		}
		byPM[pm] += b.Amount
	}
	type memberStat struct {
		Name                string
		Paid, Share         float64
		PrevPaid, PrevShare float64
		PaidPct, SharePct   int // barres à la même échelle, celle du plus gros montant
	}
	type statLink struct {
		Label, URL string
		Cur        bool
	}
	view := q.Get("vue")
	if view != "personnes" && view != "depenses" {
		view = "categories"
	}
	link := func(v url.Values, view string) string {
		v = maps.Clone(v) // la même période sert à plusieurs liens
		if view != "categories" {
			v.Set("vue", view)
		}
		if catQ != "" {
			v.Set("cat", catQ)
		}
		return c.page.Base + "/stats?" + v.Encode()
	}
	type topBill struct {
		Date, What string
		Amount     float64
	}
	sort.SliceStable(top, func(a, b int) bool { return top[a].Amount > top[b].Amount })
	data := struct {
		page
		View, Period         string // View : ce que montre le bas de la page
		PeriodName, From, To string
		Periods              []option // les périodes sans bouton à elles : deux dates, les années passées
		Quick, Views         []statLink
		Cols                 []statCol
		ByYear, Partial      bool // Partial : la période ne couvre pas tout le graphique
		Count                int
		Total                float64
		Members              []memberStat
		ByCat, MoreCat, ByPM []statRow // MoreCat : les petites catégories, repliées
		Budgets              []budgetStat
		Top                  []topBill
		PrevYear             int // 0 hors bilan d'une année
		PrevTotal            float64
		Usual                float64
		UsualMonths          int    // 0 : la période n'est pas un mois, ou le projet est trop jeune pour une habitude
		PrevNote             string // l'écart avec l'année précédente, en toutes lettres
		Cat, CatName, AllURL string // la seule catégorie montrée ; AllURL revient à toutes
		Cats                 []option
	}{page: c.page, View: view, Period: period, Count: count, Total: total, ByCat: statRows(byCat, byAmount(byCat)),
		ByPM: statRows(byPM, byAmount(byPM)), Cat: catQ, CatName: catName, Cats: choices}
	// Les mêmes dates que la période : la liste donne le même total que la ligne.
	listQ := url.Values{}
	if period != "tout" {
		listQ.Set("du", from.Format("2006-01-02"))
		listQ.Set("au", to.Format("2006-01-02"))
	}
	for i, row := range data.ByCat {
		if ids := catIDs[row.Label]; len(ids) == 1 {
			for id := range ids {
				v := maps.Clone(listQ)
				v.Set("cat", strconv.FormatInt(id, 10))
				if id == 0 {
					v.Set("cat", "none")
				}
				data.ByCat[i].URL = c.page.Base + "?" + v.Encode()
			}
		}
	}
	for table, rows := range map[string][]statRow{"categories": data.ByCat, "payment_modes": data.ByPM} {
		for i := range rows {
			if rows[i].Icon = icons[table+rows[i].Label]; rows[i].Icon == "" {
				_, size := utf8.DecodeRuneInString(rows[i].Label)
				rows[i].Icon = strings.ToUpper(rows[i].Label[:size])
			}
		}
	}
	for _, b := range top[:min(len(top), 5)] {
		data.Top = append(data.Top, topBill{time.Unix(b.Timestamp, 0).Format("02/01/2006"), b.What, b.Amount})
	}
	if year != 0 {
		data.PrevYear, data.PrevTotal = year-1, prevTotal
		for i := range data.ByCat {
			data.ByCat[i].Prev = prevCat[data.ByCat[i].Label]
		}
		if prevTotal >= cent {
			if pct := int(math.Round((total - prevTotal) / prevTotal * 100)); pct > 0 {
				data.PrevNote = c.page.Tf("%d %% de plus", pct)
			} else if pct < 0 {
				data.PrevNote = c.page.Tf("%d %% de moins", -pct)
			}
		}
	}
	if from.Day() == 1 && (period == "mois" || to.Equal(from.AddDate(0, 1, 0).Add(-time.Second))) {
		var usual map[int64]float64
		usual, data.Usual, data.UsualMonths = usualMonth(all, from)
		byName := map[string]float64{}
		if catQ != "" {
			data.Usual = 0
		}
		for id, v := range usual {
			if !keep(id) {
				continue
			}
			if catQ != "" {
				data.Usual += v
			}
			name := labels["categories"][id]
			if name == "" {
				name = none
			}
			byName[name] += v
		}
		for i := range data.ByCat {
			data.ByCat[i].Usual = byName[data.ByCat[i].Label]
		}
	}
	data.Title, data.Tab = c.page.T("Statistiques"), "stats"
	data.Cols, data.ByYear = statCols(c.page, bills, from, to, now, func(v url.Values) string { return link(v, view) })
	for i, col := range data.Cols {
		data.Cols[i].Prev = prevMonth[col.Idx-12]
		data.Partial = data.Partial || !col.On
	}
	if len(data.ByCat) > 8 {
		data.ByCat, data.MoreCat = data.ByCat[:6], data.ByCat[6:]
	}
	caps, err := s.st.Budgets(pid)
	if err != nil {
		return err
	}
	cats, err := s.st.Labels(pid, "categories", "a")
	if err != nil {
		return err
	}
	var coming map[int64]float64
	if c.page.P.ArchivedTs == nil && !s.demo { // sinon les répétitions sont arrêtées
		coming = upcoming(bills, time.Unix(s.now(), 0))
	}
	for _, l := range cats {
		limit, ok := caps[l.ID]
		if !ok || l.Name == nil || catQ != "" && catQ != strconv.FormatInt(l.ID, 10) {
			continue
		}
		spent := thisMonth[l.ID]
		bs := budgetStat{Label: *l.Name, Spent: spent, Cap: limit}
		bs.Pct = budgetPct(spent, limit)
		if bs.Over = spent-limit >= cent; bs.Over {
			bs.Note = c.page.Tf("Plafond dépassé de %s", money(spent-limit))
		} else {
			bs.Note = c.page.Tf("%d %% du plafond", bs.Pct)
		}
		if next := coming[l.ID]; next >= cent {
			bs.Next = c.page.Tf("%s à venir", money(next))
			if !bs.Over && spent+next-limit >= cent {
				bs.Next += ", " + c.page.Tf("dépassement prévu de %s", money(spent+next-limit))
			}
		}
		data.Budgets = append(data.Budgets, bs)
	}
	here := url.Values{"periode": {period}}
	// Le formulaire part des dates affichées : « Afficher » sans rien changer garde la période.
	data.From, data.To = from.Format("2006-01-02"), to.Format("2006-01-02")
	if period == "tout" && len(bills) > 0 {
		data.From, data.To = time.Unix(bills[0].Timestamp, 0).Format("2006-01-02"), time.Unix(bills[len(bills)-1].Timestamp, 0).Format("2006-01-02")
	}
	if period == "dates" {
		here.Set("du", data.From)
		here.Set("au", data.To)
		data.PeriodName = c.page.Tf("Du %s au %s", from.Format("02/01/2006"), to.Format("02/01/2006"))
		if from.Day() == 1 && to.Equal(from.AddDate(0, 1, 0).Add(-time.Second)) {
			name := monthTitle(c.page, from)
			_, size := utf8.DecodeRuneInString(name)
			data.PeriodName = strings.ToUpper(name[:size]) + name[size:]
		}
	} else if year != 0 && year < now.Year() {
		data.PeriodName = c.page.Tf("Année %d", year)
	}
	for _, o := range []struct{ value, short, name string }{{"mois", "Ce mois-ci", "Ce mois-ci"}, {"12m", "12 mois", "Les 12 derniers mois"}, {"annee", "Cette année", "Cette année"}, {"tout", "Tout", "Tout le projet"}} {
		data.Quick = append(data.Quick, statLink{c.page.T(o.short), link(url.Values{"periode": {o.value}}, view), o.value == period})
		if o.value == period {
			data.PeriodName = c.page.T(o.name)
		}
	}
	if catQ != "" {
		v := maps.Clone(here)
		if view != "categories" {
			v.Set("vue", view)
		}
		data.AllURL = c.page.Base + "/stats?" + v.Encode()
	}
	for _, o := range []option{{"categories", "Catégories"}, {"personnes", "Personnes"}, {"depenses", "Dépenses"}} {
		data.Views = append(data.Views, statLink{c.page.T(o.Label), link(here, o.Value) + "#detail", o.Value == view})
	}
	data.Periods = []option{{"dates", c.page.T("Entre deux dates")}}
	// Les années passées qui portent des dépenses, la plus récente d'abord.
	for y := now.Year() - 1; y >= 1970 && len(years) > 0; y-- {
		if years[y] {
			delete(years, y)
			data.Periods = append(data.Periods, option{strconv.Itoa(y), c.page.Tf("Année %d", y)})
		}
	}
	most := cent // jamais zéro : des montants tous négatifs diviseraient par zéro
	for _, m := range c.members {
		most = max(most, paid[m.ID], statShare(paid[m.ID], owed[m.ID]))
	}
	for _, m := range c.members {
		share, prevShare := statShare(paid[m.ID], owed[m.ID]), statShare(prevPaid[m.ID], prevOwed[m.ID])
		if math.Abs(paid[m.ID]) >= cent || math.Abs(share) >= cent || math.Abs(prevPaid[m.ID]) >= cent || math.Abs(prevShare) >= cent {
			pct := func(v float64) int { return int(max(v, 0)/most*100 + 0.5) }
			data.Members = append(data.Members, memberStat{m.Name, paid[m.ID], share, prevPaid[m.ID], prevShare, pct(paid[m.ID]), pct(share)})
		}
	}
	return s.render(w, http.StatusOK, "stats.html", data)
}

// --- Partages, liens d'invité, notifications

func (s *server) webSetShare(w http.ResponseWriter, r *http.Request, c wctx) error {
	level, _ := strconv.Atoi(r.PostFormValue("level"))
	ok, err := s.setShare(c.page.P, c.actor, strings.TrimSpace(r.PostFormValue("user")), level)
	if err != nil {
		return err
	}
	if !ok {
		return s.settingsPage(w, c, "acces", http.StatusUnprocessableEntity, c.page.T("Ce partage n’est pas valide : compte inconnu, ou c’est le propriétaire du projet."))
	}
	return done(w, r, c.page.Base+"/reglages/acces", "shared")
}

// setShare partage le projet avec un compte, change son niveau ou retire le partage (0). Faux : compte inconnu,
// propriétaire ou niveau hors bornes. La même règle pour le site et l'API.
func (s *server) setShare(p *Project, actor, user string, level int) (bool, error) {
	users, err := s.st.Users()
	if err != nil {
		return false, err
	}
	if !slices.Contains(users, user) || (p.UserID != nil && *p.UserID == user) || level < 0 || level > levelAdmin {
		return false, nil
	}
	if err := s.st.SetUserShare(p.ID, user, level); err != nil {
		return false, err
	}
	s.record(p, actor, "share", user, 0, false)
	return true, nil
}

func (s *server) webNewLink(w http.ResponseWriter, r *http.Request, c wctx) error {
	label := strings.TrimSpace(r.PostFormValue("label"))
	level, _ := strconv.Atoi(r.PostFormValue("level"))
	mid, _ := strconv.ParseInt(r.PostFormValue("member"), 10, 64)
	m, ok := memberByID(c.members, mid)
	if !ok || len(label) > 100 || (level != levelViewer && level != levelParticipant) {
		c.at = "link-new"
		return s.settingsPage(w, c, "acces", http.StatusUnprocessableEntity, c.page.T("Choisis la personne que ce lien représente et ce qu’il permet."))
	}
	if label == "" {
		label = m.Name
	}
	if err := s.st.NewLink(c.page.P.ID, label, level, &m.ID); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "linkadd", label, 0, false)
	return done(w, r, c.page.Base+"/reglages/acces", "link-added")
}

func (s *server) webDeleteLink(w http.ResponseWriter, r *http.Request, c wctx) error {
	// Le journal garde le nom de la personne du lien, jamais le jeton.
	sid, what, found := pathID(r, "sid"), "", false
	links, err := s.st.Links(c.page.P.ID)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.ID == sid {
			found = true
			what = l.Label
			if l.MemberID != nil {
				if m, ok := memberByID(c.members, *l.MemberID); ok {
					what = m.Name
				}
			}
		}
	}
	if !found {
		return seeOther(w, r, c.page.Base+"/reglages/acces")
	}
	if err := s.st.DeleteShare(c.page.P.ID, sid); err != nil {
		return err
	}
	if what != "" {
		s.record(c.page.P, c.actor, "linkdel", what, 0, false)
	}
	return done(w, r, c.page.Base+"/reglages/acces", "link-removed")
}

func (s *server) webSetNtfy(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := s.st.SetProjectNtfy(c.page.P.ID, r.PostFormValue("ntfy") == "1"); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages/notifications", "ntfy")
}

// --- Compte : mots de passe d'appli pour MoneyBuster

func (s *server) accountPage(w http.ResponseWriter, c wctx, token string) error {
	pws, err := s.st.AppPasswords(c.uid)
	if err != nil {
		return err
	}
	type row struct {
		ID             int64
		Label, Created string
	}
	data := struct {
		page
		User, Token, Server string
		Rows                []row
	}{page: c.page, User: c.uid, Token: token, Server: s.publicURL}
	data.Title = c.page.T("Mon compte")
	for _, p := range pws {
		data.Rows = append(data.Rows, row{p.ID, p.Label, time.Unix(p.Created, 0).Format("02/01/2006")})
	}
	return s.render(w, http.StatusOK, "compte.html", data)
}

func (s *server) webAccount(w http.ResponseWriter, r *http.Request, c wctx) error {
	return s.accountPage(w, c, "")
}

func (s *server) webNewAppPassword(w http.ResponseWriter, r *http.Request, c wctx) error {
	label := strings.TrimSpace(r.PostFormValue("label"))
	if r := []rune(label); len(r) > 100 {
		label = string(r[:100])
	}
	token, err := s.st.NewAppPassword(c.uid, label, s.now())
	if err != nil {
		return err
	}
	// Affiché une seule fois, dans la réponse même : rien ne permet de le relire ensuite.
	w.Header().Set("Cache-Control", "no-store")
	return s.accountPage(w, c, token)
}

func (s *server) webDeleteAppPassword(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := s.st.DeleteAppPassword(c.uid, pathID(r, "id")); err != nil {
		return err
	}
	return done(w, r, "/compte", "password-removed")
}

// --- MoneyBuster : lien cospend://, code QR, connexion intégrée

// mbLink est le lien que MoneyBuster lit (NewProjectFragment.java:716-747, applyMBLink) : le jeton
// et le mot de passe sont les deux derniers segments, le reste du chemin est l'adresse du « serveur »
// (DBProject.getRequestBaseUrl, :126-132, en tire /api/projects/… ou /ocs/v2.php/…/public/projects/…).
// Le mot de passe « no-pass » est voulu : vide, MoneyBuster passerait par le compte configuré
// (VersatileProjectSyncClient.java:110-116) et enverrait le jeton comme identifiant de projet.
func (s *server) mbLink(token string) string {
	u, err := url.Parse(s.publicURL)
	if err != nil {
		return ""
	}
	scheme := map[string]string{"https": "cospend", "http": "cospend+http"}[u.Scheme]
	if u.Host == "" || scheme == "" {
		return ""
	}
	return scheme + "://" + u.Host + strings.TrimRight(u.Path, "/") + "/index.php/apps/cospend/" + url.PathEscape(token) + "/no-pass"
}

// webLinkQR sert le code QR d'un lien d'invité : réservé aux administrateurs, et le jeton n'est pas dans l'adresse.
func (s *server) webLinkQR(w http.ResponseWriter, r *http.Request, c wctx) error {
	links, err := s.st.Links(c.page.P.ID)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.ID != pathID(r, "sid") || l.HasPw || s.mbLink(l.Token) == "" {
			continue
		}
		code, err := qr.Encode(s.mbLink(l.Token), qr.M)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, err = w.Write(code.PNG())
		return err
	}
	http.NotFound(w, r)
	return nil
}

type flowPage struct {
	page
	App, User, Label string
	Ready            bool
	Link             template.URL
}

// webLoginFlow est la page où la WebView de MoneyBuster atterrit (AccountActivity.java:353) : la personne est
// déjà identifiée par le proxy, il reste à lui demander si elle veut connecter l'appli.
func (s *server) webLoginFlow(w http.ResponseWriter, r *http.Request, c wctx) error {
	app := flowApp(r)
	c.page.Title, c.page.Bare = c.page.Tf("Connecter %s", app), true
	status := http.StatusOK
	if !s.publicOK() {
		status = http.StatusUnprocessableEntity
	}
	return s.render(w, status, "moneybuster.html", flowPage{page: c.page, App: app, User: c.uid, Ready: status == http.StatusOK})
}

// webLoginFlowDone crée le mot de passe d'appli et rend la page qui ouvre nc://login/… : la WebView ne suit
// que cette adresse (AccountActivity.java:357-362), au format que parseLoginDataUrl découpe (:447-480).
// Une page 200 plutôt qu'une redirection 3xx : un lien visible sert si la WebView ne suit pas la redirection
// vers un schéma inconnu, ce que rien ici ne permet d'essayer sans téléphone.
func (s *server) webLoginFlowDone(w http.ResponseWriter, r *http.Request, c wctx) error {
	if !s.publicOK() {
		return s.webLoginFlow(w, r, c)
	}
	app := flowApp(r)
	label := app + ", " + time.Unix(s.now(), 0).Format("02/01/2006")
	pw, err := s.st.NewAppPassword(c.uid, label, s.now())
	if err != nil {
		return err
	}
	link := "nc://login/server:" + url.QueryEscape(s.publicURL) + "&user:" + url.QueryEscape(c.uid) + "&password:" + url.QueryEscape(pw)
	// html/template ne laisse passer aucune adresse dans content : l'attribut est écrit ici, échappé.
	c.page.Title, c.page.Bare, c.page.Refresh = c.page.Tf("Connecter %s", app), true, template.HTMLAttr(`content="0;url=`+html.EscapeString(link)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	return s.render(w, http.StatusOK, "moneybuster.html", flowPage{page: c.page, App: app, User: c.uid, Label: label, Ready: true, Link: template.URL(link)})
}

// flowApp nomme l'appli qui ouvre la page : Cowspent se signale dans le User-Agent de sa WebView, MoneyBuster non.
func flowApp(r *http.Request) string {
	if strings.Contains(r.UserAgent(), "Cowspent") {
		return "Cowspent"
	}
	return "MoneyBuster"
}

func (s *server) publicOK() bool { return s.mbLink("x") != "" }
