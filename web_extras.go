package main

// Suivi (journal, corbeille, statistiques, export), partages, compte et notifications.

import (
	"encoding/csv"
	"errors"
	"html"
	"html/template"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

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
func (s *server) record(p *Project, actor, action, what string, notify bool) {
	if err := s.st.AddJournal(p.ID, s.now(), actor, action, what); err != nil {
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
	s.record(&p, actor, action, billLine(b), true)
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

func (s *server) webJournal(w http.ResponseWriter, r *http.Request, c wctx) error {
	entries, err := s.st.Journal(c.page.P.ID, 200)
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
		actor := e.Actor // « invité » est écrit en français dans le journal, traduit ici
		if e.Actor == "invité" {
			actor = c.page.T("invité")
		} else if name, ok := strings.CutSuffix(e.Actor, " (invité)"); ok {
			actor = name + " (" + c.page.T("invité") + ")"
		}
		data.Rows = append(data.Rows, row{time.Unix(e.Ts, 0).Format("02/01/2006 15:04"), actor, c.page.T(actions[e.Action][0]), e.What})
	}
	return s.render(w, http.StatusOK, "journal.html", data)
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
	s.record(c.page.P, c.actor, "restore", billLine(*b), true)
	s.checkBudget(c.page.P, *b) // une dépense restaurée recompte dans le mois
	return done(w, r, c.page.Base+"/corbeille", "restored")
}

func (s *server) webPurgeBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	if c.page.P.DeletionDisabled {
		s.errorPage(w, c.page, http.StatusForbidden, "Suppression désactivée", "Ce projet n’autorise pas la suppression des dépenses.")
		return nil
	}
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
	s.record(c.page.P, c.actor, "delete", billLine(*b), true)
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
	s.record(c.page.P, c.actor, "empty", "", false)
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
	Label        string
	Amount, Part float64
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
		if v := totals[k]; v >= cent {
			// Une dépense négative venue de l'API peut annuler le total : la barre reste entre 0 et 100.
			part := 0.0
			if sum > 0 {
				part = min(v/sum*100, 100)
			}
			rows = append(rows, statRow{Label: k, Amount: v, Part: part, Pct: int(part + 0.5)})
		}
	}
	return rows
}

// monthRow : les dépenses d'un mois civil. byCat est indexé par identifiant de catégorie.
type monthRow struct {
	Label string
	Total float64
	Pct   int // largeur de la barre sur 100, par rapport au mois le plus dépensé
	Cats  []statRow
	byCat map[int64]float64
}

// evolution range les dépenses des 12 derniers mois civils (le mois de now compris, le dernier de la liste),
// en laissant de côté les remboursements comme le reste de la page. Un mois sans dépense a un total nul.
func evolution(bills []Bill, now time.Time) []monthRow {
	first := time.Date(now.Year(), now.Month()-11, 1, 0, 0, 0, 0, time.Local)
	rows := make([]monthRow, 12)
	for i := range rows {
		rows[i] = monthRow{Label: first.AddDate(0, i, 0).Format("01/2006"), byCat: map[int64]float64{}}
	}
	for _, b := range bills {
		t := time.Unix(b.Timestamp, 0)
		i := (t.Year()-first.Year())*12 + int(t.Month()-first.Month())
		if i < 0 || i > 11 || b.CategoryID == categoryReimburse {
			continue
		}
		rows[i].Total += b.Amount
		rows[i].byCat[b.CategoryID] += b.Amount
	}
	var top float64
	for _, r := range rows {
		top = max(top, r.Total)
	}
	for i := range rows {
		if top > 0 && rows[i].Total > 0 {
			rows[i].Pct = int(rows[i].Total/top*100 + 0.5)
		}
	}
	return rows
}

// budgetStat : le plafond d'une catégorie et ce qui en est dépensé ce mois-ci.
type budgetStat struct {
	Label      string
	Spent, Cap float64
	Pct        int // borné à 100
	Over       bool
	Note       string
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
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, c.page.T("Les plafonds ne sont pas enregistrés : corrige les champs signalés."))
	}
	if err := s.st.SetBudgets(c.page.P.ID, ids, caps); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages", "budgets")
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
	from := now.AddDate(-1, 0, 0)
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
	labels := map[string]map[int64]string{}
	for _, table := range []string{"categories", "payment_modes"} {
		labels[table] = map[int64]string{}
		ls, err := s.st.Labels(pid, table, "a")
		if err != nil {
			return err
		}
		for _, l := range ls {
			if l.Name != nil {
				labels[table][l.ID] = *l.Name
			}
		}
	}
	idx := map[int64]Member{}
	for _, m := range c.members {
		idx[m.ID] = m
	}
	none := c.page.T("Sans catégorie")
	paid, owed := map[int64]float64{}, map[int64]float64{}
	byCat, byPM, byMonth := map[string]float64{}, map[string]float64{}, map[string]float64{}
	var months []string
	var total, prevTotal float64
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
		if year != 0 && !t.Before(prevFrom) && !t.After(prevTo) {
			cat := labels["categories"][b.CategoryID]
			if cat == "" {
				cat = none
			}
			prevTotal += b.Amount
			prevCat[cat] += b.Amount
		}
		if t.Before(from) || t.After(to) {
			continue
		}
		count++
		top = append(top, b)
		total += b.Amount
		paid[b.PayerID] += b.Amount
		var weights float64
		for _, id := range b.OwerIDs {
			if m, ok := idx[id]; ok {
				weights += weightOf(m)
			}
		}
		for _, id := range b.OwerIDs {
			if m, ok := idx[id]; ok {
				owed[id] += b.Amount * weightOf(m) / weights
			}
		}
		cat := labels["categories"][b.CategoryID]
		if cat == "" {
			cat = none
		}
		byCat[cat] += b.Amount
		pm := labels["payment_modes"][b.PaymentModeID]
		if pm == "" {
			pm = c.page.T("Non précisé")
		}
		byPM[pm] += b.Amount
		month := t.Format("01/2006")
		if _, seen := byMonth[month]; !seen {
			months = append(months, month)
		}
		byMonth[month] += b.Amount
	}
	type memberStat struct {
		Name        string
		Paid, Share float64
	}
	type topBill struct {
		Date, What string
		Amount     float64
	}
	sort.SliceStable(top, func(a, b int) bool { return top[a].Amount > top[b].Amount })
	data := struct {
		page
		Period, From, To     string
		Periods              []option
		Count                int
		Total                float64
		Members              []memberStat
		ByCat, ByPM, ByMonth []statRow
		Evolution            []monthRow
		Budgets              []budgetStat
		Top                  []topBill
		PrevYear             int // 0 hors bilan d'une année
		PrevTotal            float64
		PrevNote             string // l'écart avec l'année précédente, en toutes lettres
	}{page: c.page, Period: period, Count: count, Total: total, ByCat: statRows(byCat, byAmount(byCat)),
		ByPM: statRows(byPM, byAmount(byPM)), ByMonth: statRows(byMonth, months)}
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
	data.Title, data.Tab = c.page.T("Statistiques"), "stats"
	// Les 12 derniers mois ne dépendent pas de la période choisie plus haut. Le tableau reste caché tant qu'il n'y a rien.
	evol := evolution(bills, now)
	for i := range evol {
		if evol[i].Total != 0 {
			data.Evolution = evol
		}
		var names []string
		byName := map[string]float64{}
		for id, v := range evol[i].byCat {
			n := labels["categories"][id]
			if n == "" {
				n = none
			}
			byName[n] += v
		}
		for n := range byName {
			names = append(names, n)
		}
		sort.Slice(names, func(a, b int) bool {
			return byName[names[a]] > byName[names[b]] || (byName[names[a]] == byName[names[b]] && names[a] < names[b])
		})
		for _, n := range names {
			evol[i].Cats = append(evol[i].Cats, statRow{Label: n, Amount: byName[n]})
		}
	}
	caps, err := s.st.Budgets(pid)
	if err != nil {
		return err
	}
	cats, err := s.st.Labels(pid, "categories", "a")
	if err != nil {
		return err
	}
	for _, l := range cats {
		limit, ok := caps[l.ID]
		if !ok || l.Name == nil {
			continue
		}
		spent := evol[11].byCat[l.ID]
		bs := budgetStat{Label: *l.Name, Spent: spent, Cap: limit}
		bs.Pct = budgetPct(spent, limit)
		if bs.Over = spent-limit >= cent; bs.Over {
			bs.Note = c.page.Tf("Plafond dépassé de %s", money(spent-limit))
		} else {
			bs.Note = c.page.Tf("%d %% du plafond", bs.Pct)
		}
		data.Budgets = append(data.Budgets, bs)
	}
	if period == "dates" {
		data.From, data.To = q.Get("du"), q.Get("au")
	}
	for _, o := range []option{{"12m", "Les 12 derniers mois"}, {"mois", "Ce mois-ci"}, {"annee", "Cette année"}, {"tout", "Tout le projet"}, {"dates", "Entre deux dates"}} {
		data.Periods = append(data.Periods, option{o.Value, c.page.T(o.Label)})
	}
	// Les années passées qui portent des dépenses, la plus récente d'abord.
	for y := now.Year() - 1; y >= 1970 && len(years) > 0; y-- {
		if years[y] {
			delete(years, y)
			data.Periods = append(data.Periods, option{strconv.Itoa(y), c.page.Tf("Année %d", y)})
		}
	}
	for _, m := range c.members {
		if paid[m.ID] >= cent || owed[m.ID] >= cent {
			data.Members = append(data.Members, memberStat{m.Name, paid[m.ID], owed[m.ID]})
		}
	}
	return s.render(w, http.StatusOK, "stats.html", data)
}

// --- Partages, liens d'invité, notifications

func (s *server) webSetShare(w http.ResponseWriter, r *http.Request, c wctx) error {
	user := strings.TrimSpace(r.PostFormValue("user"))
	level, _ := strconv.Atoi(r.PostFormValue("level"))
	users, err := s.st.Users()
	if err != nil {
		return err
	}
	known := false
	for _, u := range users {
		known = known || u == user
	}
	owner := c.page.P.UserID != nil && *c.page.P.UserID == user
	if !known || owner || level < 0 || level > levelAdmin {
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, c.page.T("Ce partage n’est pas valide : compte inconnu, ou c’est le propriétaire du projet."))
	}
	if err := s.st.SetUserShare(c.page.P.ID, user, level); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "share", user, false)
	return done(w, r, c.page.Base+"/reglages", "shared")
}

func (s *server) webNewLink(w http.ResponseWriter, r *http.Request, c wctx) error {
	label := strings.TrimSpace(r.PostFormValue("label"))
	level, _ := strconv.Atoi(r.PostFormValue("level"))
	mid, _ := strconv.ParseInt(r.PostFormValue("member"), 10, 64)
	m, ok := memberByID(c.members, mid)
	if !ok || len(label) > 100 || (level != levelViewer && level != levelParticipant) {
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, c.page.T("Choisis la personne que ce lien représente et ce qu’il permet."))
	}
	if label == "" {
		label = m.Name
	}
	if err := s.st.NewLink(c.page.P.ID, label, level, &m.ID); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "linkadd", label, false)
	return done(w, r, c.page.Base+"/reglages", "link-added")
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
		return seeOther(w, r, c.page.Base+"/reglages")
	}
	if err := s.st.DeleteShare(c.page.P.ID, sid); err != nil {
		return err
	}
	if what != "" {
		s.record(c.page.P, c.actor, "linkdel", what, false)
	}
	return done(w, r, c.page.Base+"/reglages", "link-removed")
}

func (s *server) webSetNtfy(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := s.st.SetProjectNtfy(c.page.P.ID, r.PostFormValue("ntfy") == "1"); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages", "ntfy")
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
