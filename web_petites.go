package main

// Petites évolutions du web : calcul dans le montant, pourcentages, rappel des soldes, déplacement d'une dépense.

import (
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// parseExpr lit un montant saisi, ou un calcul simple : nombres reliés par + - * (la multiplication d'abord).
// Rien d'autre : ni division, ni parenthèses, ni signe en tête. Le résultat doit être fini, plus grand que zéro et sous le milliard.
func parseExpr(s string) (float64, bool) {
	s = amountText.Replace(s)
	total, sign, i := 0.0, 1.0, 0
	for {
		term := 1.0
		for {
			j := i
			for j < len(s) && (s[j] == '.' || s[j] >= '0' && s[j] <= '9') {
				j++
			}
			n, err := strconv.ParseFloat(s[i:j], 64) // « » (opérateur en tête ou doublé), « 1.2.3 » et les débordements échouent ici
			if err != nil {
				return 0, false
			}
			term *= n
			if i = j; i < len(s) && s[i] == '*' {
				i++
				continue
			}
			break
		}
		total += sign * term
		if i == len(s) {
			return total, total > 0 && total < 1e9 // NaN et Inf échouent aussi
		}
		switch s[i] {
		case '+':
			sign = 1
		case '-':
			sign = -1
		default:
			return 0, false
		}
		i++
	}
}

// pctTolerance : l'écart au total de 100 que l'arrondi de la saisie peut laisser (un centième).
const pctTolerance = 0.01 + 1e-9

// pctToAmounts convertit des pourcentages en montants au centime. Le centime d'arrondi qui manque ou qui dépasse
// va à la personne au plus gros pourcentage, la première de la liste en cas d'égalité : la somme fait toujours le montant.
func pctToAmounts(members []Member, pct map[int64]float64, amount float64) map[int64]float64 {
	total := int64(math.Round(amount * 100))
	cents, got, big := map[int64]int64{}, int64(0), int64(0)
	for _, m := range members {
		cents[m.ID] = int64(math.Round(float64(total) * pct[m.ID] / 100))
		got += cents[m.ID]
		if pct[m.ID] > pct[big] {
			big = m.ID
		}
	}
	cents[big] += total - got
	// Quelques centimes entre beaucoup de monde : ce que le plus gros ne peut pas rendre est repris aux autres.
	for _, m := range members {
		for cents[big] < 0 && cents[m.ID] > 0 {
			cents[m.ID]--
			cents[big]++
		}
	}
	out := map[int64]float64{}
	for id, c := range cents {
		out[id] = float64(c) / 100
	}
	return out
}

// --- Rappel des soldes

func (s *server) webSetRemind(w http.ResponseWriter, r *http.Request, c wctx) error {
	every := r.PostFormValue("remind")
	if every != "w" && every != "m" {
		every = ""
	}
	if err := s.st.SetProjectRemind(c.page.P.ID, every, s.now()); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages/notifications", "remind")
}

// runReminders envoie, pour chaque projet qui le demande, le rappel des remboursements proposés quand la périodicité
// est écoulée depuis le dernier envoi. Appelé par repeatLoop, donc au plus une fois par heure.
func (s *server) runReminders() {
	due, err := s.st.Reminders()
	if err != nil {
		log.Printf("rappels : %v", err)
		return
	}
	now := s.now()
	for _, d := range due {
		p, err := s.st.Project(d.ID)
		if err != nil || !s.ntfyOn(&p) {
			continue
		}
		last := time.Unix(d.Last, 0)
		if next := map[string]time.Time{"w": last.AddDate(0, 0, 7), "m": last.AddDate(0, 1, 0)}[d.Every]; now < next.Unix() {
			continue
		}
		bal, members, err := s.balances(d.ID)
		if err != nil {
			log.Printf("rappels : %v", err)
			continue
		}
		plan := settlePlan(bal, members)
		if len(plan) == 0 {
			continue
		}
		// La date est notée avant l'envoi : au pire un rappel perdu, jamais deux.
		if err := s.st.MarkReminded(d.ID, now); err != nil {
			log.Printf("rappels : %v", err)
			continue
		}
		pg := page{Lang: s.ntfyLang}
		text := pg.Tf("Rappel : soldes à régler dans %s", p.Name)
		for _, t := range plan {
			text += "\n" + pg.Tf("%s doit %s à %s", t.FromName, money(t.Amount), t.ToName)
		}
		s.push(&p, text)
	}
}

// --- Déplacer une dépense vers un autre projet

// moveTargets : les autres projets en cours du compte où il peut ajouter une dépense.
func (s *server) moveTargets(uid, except string) ([]option, error) {
	ids, err := s.st.ProjectIDsOf(uid)
	if err != nil {
		return nil, err
	}
	var out []option
	for _, id := range ids {
		if id == except {
			continue
		}
		p, err := s.st.Project(id)
		if err != nil {
			return nil, err
		}
		if level, err := s.st.AccessLevel(uid, id); err != nil {
			return nil, err
		} else if p.ArchivedTs == nil && level >= levelParticipant {
			out = append(out, option{id, p.Name})
		}
	}
	return out, nil
}

func norm(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func (s *server) webMoveBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	if c.page.P.DeletionDisabled { // le déplacement retire la dépense d'ici pour de bon
		s.errorPage(w, c.page, http.StatusForbidden, "Suppression désactivée", "Ce projet n’autorise pas la suppression des dépenses.")
		return nil
	}
	toID := r.PostFormValue("to")
	defer s.lockBills(r)()
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	m, err := s.moveBill(c.uid, c.actor, c.page.P, c.members, *b, toID)
	if err != nil {
		return err
	}
	switch {
	case m.status == http.StatusNotFound:
		s.errorPage(w, c.page, m.status, "Projet introuvable", "Ce projet n’existe pas, ou il n’est pas partagé avec toi.")
	case m.status == http.StatusForbidden:
		s.errorPage(w, c.page, m.status, "Action non permise", "Ton accès à ce projet ne permet pas cette action.")
	case len(m.missing) > 0:
		s.errorPage(w, c.page, m.status, "Déplacement impossible",
			c.page.Tf("Ces personnes manquent dans « %s » (ou y sont en double) : %s. Ajoute-les d’abord : la dépense n’a pas été déplacée.", m.dest.Name, joinNames(m.missing, c.page.T("et"))))
	case m.status != 0:
		s.errorPage(w, c.page, m.status, "Déplacement impossible", "Choisis un autre projet, en cours, dans la liste.")
	default:
		return done(w, r, "/p/"+url.PathEscape(toID), "moved")
	}
	return nil
}

// moved : le résultat d'un déplacement. status non nul : refusé, rien n'a bougé ; missing : les personnes à ajouter d'abord.
type moved struct {
	status  int
	dest    Project
	bill    Bill
	missing []string
}

// moveBill déplace une dépense hors corbeille de from vers toID, pour le compte uid. L'appelant a vérifié qu'il peut
// saisir dans from et que from permet la suppression.
func (s *server) moveBill(uid, actor string, from *Project, members []Member, b Bill, toID string) (moved, error) {
	var out moved
	dest, err := s.st.Project(toID)
	if err != nil && !errors.Is(err, errNotFound) {
		return out, err
	}
	level := 0
	if err == nil {
		if level, err = s.st.AccessLevel(uid, toID); err != nil {
			return out, err
		}
	}
	out.dest = dest
	switch {
	case level < levelViewer:
		out.status = http.StatusNotFound
	case level < levelParticipant:
		out.status = http.StatusForbidden
	case toID == from.ID || dest.ArchivedTs != nil:
		out.status = http.StatusUnprocessableEntity
	}
	if out.status != 0 {
		return out, nil
	}

	// Personnes : retrouvées par leur nom. Un nom absent ou en double dans la destination refuse tout le déplacement.
	destMembers, err := s.st.Members(toID, 0)
	if err != nil {
		return out, err
	}
	byName := map[string]int64{}
	for _, m := range destMembers {
		if _, dup := byName[norm(m.Name)]; dup {
			byName[norm(m.Name)] = -1
		} else {
			byName[norm(m.Name)] = m.ID
		}
	}
	names := map[int64]string{}
	for _, m := range members {
		names[m.ID] = m.Name
	}
	var missing []string
	look := func(id int64) int64 {
		name, ok := names[id]
		if !ok {
			return 0 // une personne disparue du projet : les soldes l'ignorent déjà
		}
		if to := byName[norm(name)]; to > 0 {
			return to
		}
		for _, m := range missing {
			if m == name {
				return 0
			}
		}
		missing = append(missing, name)
		return 0
	}
	payer, owers := look(b.PayerID), make([]int64, 0, len(b.OwerIDs))
	for _, id := range b.OwerIDs {
		if to := look(id); to != 0 {
			owers = append(owers, to)
		}
	}
	if len(missing) > 0 {
		out.status, out.missing = http.StatusUnprocessableEntity, missing
		return out, nil
	}
	if payer == 0 {
		return out, errors.New("déplacement : payeur introuvable")
	}

	// Catégorie et moyen de paiement : retrouvés par nom, sinon vides.
	nb := Bill{ProjectID: toID, What: b.What, Comment: b.Comment, Amount: b.Amount, Timestamp: b.Timestamp, PayerID: payer,
		PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: s.now()}
	same := func(table string, id int64) (Label, error) {
		from, err := s.st.Labels(from.ID, table, "a")
		if err != nil {
			return Label{}, err
		}
		to, err := s.st.Labels(toID, table, "a")
		if err != nil {
			return Label{}, err
		}
		for _, f := range from {
			for _, t := range to {
				if f.ID == id && f.Name != nil && t.Name != nil && norm(*f.Name) == norm(*t.Name) {
					return t, nil
				}
			}
		}
		return Label{}, nil
	}
	if b.CategoryID == categoryReimburse {
		nb.CategoryID = b.CategoryID
	} else if l, err := same("categories", b.CategoryID); err != nil {
		return out, err
	} else {
		nb.CategoryID = l.ID
	}
	if l, err := same("payment_modes", b.PaymentModeID); err != nil {
		return out, err
	} else if nb.PaymentModeID = l.ID; l.OldID != nil && *l.OldID != "" {
		nb.PaymentMode = *l.OldID
	}

	if err := s.st.MoveBill(from.ID, b.ID, &nb, owers); err != nil {
		return out, err
	}
	s.record(from, actor, "moveout", billLine(nb)+" ("+dest.Name+")", b.ID, true)
	s.record(&dest, actor, "movein", billLine(nb)+" ("+from.Name+")", nb.ID, true)
	s.checkBudget(&dest, nb)
	out.bill = nb
	out.bill.OwerIDs = owers
	return out, nil
}

// webBulk applique une même catégorie, un même moyen de paiement ou un même payeur à plusieurs dépenses :
// celles cochées, ou toutes celles de la recherche. Le premier envoi montre ce qui va changer, le second écrit.
func (s *server) webBulk(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := r.ParseForm(); err != nil {
		s.errorPage(w, c.page, http.StatusBadRequest, "Formulaire illisible", "Le formulaire envoyé est trop gros ou abîmé.")
		return nil
	}
	defer s.lockBills(r)()
	pid, f := c.page.P.ID, r.PostForm
	filter, picked := billFilterOf(f)
	all := f.Get("all") == "1"
	data := struct {
		page
		Error, Back string
		Count, Kept int
		Changes     []string
		Fields      [][2]string // le formulaire reçu, renvoyé tel quel avec la confirmation
	}{page: c.page}
	back := listQuery(filter.Search, picked, true)
	if n, err := strconv.ParseInt(f.Get("page"), 10, 64); err == nil && n > 0 {
		back.Set("page", strconv.FormatInt(n, 10)) // retour à la page où les cases ont été cochées
	}
	data.Back = c.page.Base + "?" + back.Encode()
	data.Title, data.Tab, data.Sub = c.page.T("Modifier plusieurs dépenses"), "depenses", true
	fail := func(msg string) error {
		data.Error = msg
		return s.render(w, http.StatusUnprocessableEntity, "lot.html", data)
	}
	gone := func() error { return fail(c.page.T("Ce choix n’existe plus dans ce projet.")) }
	// Champ vide : ne pas changer. Zéro : aucune catégorie, aucun moyen de paiement.
	target := func(name string) (*int64, bool) {
		if f.Get(name) == "" {
			return nil, true
		}
		id, err := strconv.ParseInt(f.Get(name), 10, 64)
		return &id, err == nil && id >= 0
	}
	label := func(id *int64, table, title, none string) (Label, bool, error) {
		if id == nil {
			return Label{}, true, nil
		}
		if *id == 0 {
			data.Changes = append(data.Changes, title+" : "+none)
			return Label{}, true, nil
		}
		labels, err := s.st.Labels(pid, table, "a")
		for _, l := range labels {
			if l.ID == *id {
				name := ""
				if l.Name != nil {
					name = *l.Name
				}
				data.Changes = append(data.Changes, title+" : "+name)
				return l, true, err
			}
		}
		return Label{}, false, err
	}
	cat, okCat := target("to-cat")
	pm, okPm := target("to-pm")
	payer, okPayer := target("to-payer")
	if !okCat || !okPm || !okPayer {
		return gone()
	}
	if _, ok, err := label(cat, "categories", c.page.T("Catégorie"), c.page.T("Aucune")); err != nil {
		return err
	} else if !ok {
		return gone()
	}
	mode, ok, err := label(pm, "payment_modes", c.page.T("Moyen de paiement"), c.page.T("Aucun"))
	if err != nil {
		return err
	} else if !ok {
		return gone()
	}
	letter := "n" // la lettre des anciens clients de Cospend suit le moyen de paiement
	if mode.OldID != nil && *mode.OldID != "" {
		letter = *mode.OldID
	}
	if payer != nil {
		m, ok := memberByID(c.members, *payer)
		if !ok || !m.Activated {
			return gone()
		}
		data.Changes = append(data.Changes, c.page.T("Payé par")+" : "+m.Name)
	}
	if cat == nil && pm == nil && payer == nil {
		return fail(c.page.T("Choisis au moins un changement : catégorie, moyen de paiement ou payeur."))
	}
	var bills []Bill
	if all {
		if bills, err = s.st.Bills(pid, filter); err != nil {
			return err
		}
	} else {
		seen := map[int64]bool{}
		for _, v := range f["id"] {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || seen[id] {
				continue
			}
			seen[id] = true
			b, err := s.st.Bill(pid, id)
			if errors.Is(err, errNotFound) {
				continue // supprimée entre-temps
			} else if err != nil {
				return err
			}
			if b.Deleted == 0 {
				bills = append(bills, b)
			}
		}
	}
	if len(bills) == 0 {
		return fail(c.page.T("Coche au moins une dépense."))
	}
	var changed []*Bill
	for i := range bills {
		b := &bills[i]
		oldCat, oldPayer, oldPm := b.CategoryID, b.PayerID, b.PaymentModeID
		// Un remboursement garde sa catégorie et son payeur : les changer fausserait les soldes et les stats.
		if b.CategoryID == categoryReimburse {
			if cat != nil || payer != nil {
				data.Kept++
			}
		} else {
			if cat != nil {
				b.CategoryID = *cat
			}
			if payer != nil {
				b.PayerID = *payer
			}
		}
		if pm != nil && b.PaymentModeID != *pm {
			b.PaymentModeID, b.PaymentMode = *pm, letter
		}
		if b.CategoryID != oldCat || b.PayerID != oldPayer || b.PaymentModeID != oldPm {
			changed = append(changed, b)
		}
	}
	data.Count = len(changed)
	if data.Count == 0 {
		return fail(c.page.T("Rien à modifier : ces dépenses ont déjà ces valeurs, ou ce sont des remboursements."))
	}
	// Le nombre affiché fait partie de l'accord : s'il a changé entre-temps, la confirmation est redemandée.
	if f.Get("confirm") != "1" || f.Get("count") != strconv.Itoa(data.Count) {
		for _, k := range []string{"q", "payer", "who", "cat", "pm", "du", "au", "page", "all", "to-cat", "to-pm", "to-payer", "id"} {
			for _, v := range f[k] {
				data.Fields = append(data.Fields, [2]string{k, v})
			}
		}
		return s.render(w, http.StatusOK, "lot.html", data)
	}
	if err := s.writeBulk(c, changed, cat != nil); err != nil {
		return err
	}
	return done(w, r, c.page.Base, "bulk")
}

// writeBulk écrit un lot de dépenses changées, avec une ligne de journal chacune et une seule notification.
// recat : leur catégorie a changé, donc les plafonds sont à revoir.
func (s *server) writeBulk(c wctx, changed []*Bill, recat bool) error {
	if err := s.st.BulkSet(c.page.P.ID, changed, s.now()); err != nil {
		return err
	}
	type monthCat struct {
		month string
		cat   int64
	}
	seen := map[monthCat]bool{} // le plafond d'une catégorie se vérifie une fois par mois touché
	for _, b := range changed {
		s.record(c.page.P, c.actor, "edit", billLine(*b), b.ID, false)
		if k := (monthCat{time.Unix(b.Timestamp, 0).Format("2006-01"), b.CategoryID}); recat && b.CategoryID > 0 && !seen[k] {
			seen[k] = true
			s.checkBudget(c.page.P, *b)
		}
	}
	if len(changed) == 1 {
		s.notify(c.page.P, c.actor, "edit")
	} else {
		s.push(c.page.P, page{Lang: s.ntfyLang}.Tf("%s a modifié %d dépenses dans %s", c.actor, len(changed), c.page.P.Name))
	}
	return nil
}

// --- Dépenses répétées

// repeatLabel dit la fréquence ; le pas ne compte que pour « d », « w », « m » et « y ».
func (p page) repeatLabel(b Bill) string {
	if b.RepeatFreq > 1 {
		if f, ok := map[string]string{"d": "Tous les %d jours", "w": "Toutes les %d semaines", "m": "Tous les %d mois", "y": "Tous les %d ans"}[b.Repeat]; ok {
			return p.Tf(f, b.RepeatFreq)
		}
	}
	for _, o := range repeats {
		if o.Value == b.Repeat {
			return p.T(o.Label)
		}
	}
	return b.Repeat
}

// runningRepeat : la prochaine date d'une répétition encore en cours ; faux pour une dépense simple ou terminée.
func runningRepeat(b Bill) (time.Time, bool) {
	if b.Repeat == "n" || b.Repeat == "" {
		return time.Time{}, false
	}
	next, ok := nextRepeat(b)
	return next, ok && (b.RepeatUntil == nil || *b.RepeatUntil == "" || next.Format("2006-01-02") <= *b.RepeatUntil)
}

func (s *server) webRepeats(w http.ResponseWriter, r *http.Request, c wctx) error {
	zero := int64(0)
	bills, err := s.st.Bills(c.page.P.ID, BillFilter{Deleted: &zero})
	if err != nil {
		return err
	}
	type row struct {
		ID                int64
		What, Payer, Freq string
		Next, Until       string
		Gone              string // qui n'est plus dans le partage, mais paie ou doit encore à chaque fois
		Day, Skip         string // prochaine date et date sautée, AAAA-MM-JJ et jour affiché
		Amount            float64
		next              time.Time
	}
	data := struct {
		page
		Rows    []row
		Monthly float64
		Stopped bool
	}{page: c.page, Stopped: c.page.P.ArchivedTs != nil || s.demo}
	data.Title, data.Tab, data.Sub = c.page.T("Dépenses répétées"), "reglages", true
	names, out := map[int64]string{}, map[int64]bool{}
	for _, m := range c.members {
		names[m.ID], out[m.ID] = m.Name, !m.Activated
	}
	for _, b := range bills {
		next, ok := runningRepeat(b)
		if !ok {
			continue
		}
		until := ""
		if b.RepeatUntil != nil {
			until = *b.RepeatUntil
		}
		rw := row{ID: b.ID, What: b.What, Payer: names[b.PayerID], Freq: c.page.repeatLabel(b), Amount: b.Amount, next: next}
		var gone []string
		for i, id := range append([]int64{b.PayerID}, b.OwerIDs...) {
			// « Toutes les personnes actives » choisit les autres à chaque fois : seul le payeur reste.
			if out[id] && (i == 0 || b.RepeatAllActive == 0) && !slices.Contains(gone, names[id]) {
				gone = append(gone, names[id])
			}
		}
		rw.Gone = strings.Join(gone, ", ")
		if until != "" {
			if t, err := time.Parse("2006-01-02", until); err == nil {
				rw.Until = t.Format("02/01/2006")
			}
		}
		if !data.Stopped { // arrêtée, une répétition n'a plus de prochaine date ni de coût à venir
			rw.Next, rw.Day = next.Format("02/01/2006"), next.Format("2006-01-02")
			if t, err := time.Parse("2006-01-02", b.RepeatSkip); err == nil {
				rw.Skip = t.Format("02/01/2006")
			}
			if b.CategoryID != categoryReimburse { // il se répète aussi, donc il est listé, mais ce n'est pas une dépense
				data.Monthly += monthlyCost(b)
			}
		}
		data.Rows = append(data.Rows, rw)
	}
	sort.SliceStable(data.Rows, func(i, j int) bool { return data.Rows[i].next.Before(data.Rows[j].next) })
	return s.render(w, http.StatusOK, "repetees.html", data)
}

// webRepeatAct arrête une répétition, saute sa prochaine date ou remet la date sautée. La page envoie la date qu'elle
// affichait : un double clic ou une page ancienne ne saute pas la suivante.
func (s *server) webRepeatAct(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := r.ParseForm(); err != nil {
		return s.badForm(w, c)
	}
	defer s.lockBills(r)()
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	back, code, was := c.page.Base+"/repetees", "", b.Repeat
	next, ok := nextRepeat(*b)
	switch act := r.PostFormValue("act"); {
	case !ok: // déjà arrêtée, ou passée à l'échéance suivante
	case act == "arreter":
		b.Repeat, b.RepeatUntil, code = "n", nil, "repeat-stopped"
	case act == "sauter" && r.PostFormValue("day") == next.Format("2006-01-02"):
		b.RepeatSkip, code = r.PostFormValue("day"), "repeat-skipped"
	case act == "remettre" && b.RepeatSkip != "":
		b.RepeatSkip, code = "", "repeat-unskipped"
	}
	if code == "" {
		return seeOther(w, r, back)
	}
	b.LastChanged = s.now()
	if ok, err := s.st.SetRepeat(b, was); err != nil {
		return err
	} else if !ok { // passée à l'échéance suivante depuis la lecture : la page relue montre la nouvelle dépense
		return seeOther(w, r, back)
	}
	s.record(c.page.P, c.actor, "edit", billLine(*b), b.ID, true)
	return done(w, r, back, code)
}

// webSimilar (#64) : appelée par static/doublon.js pendant la saisie d'une nouvelle dépense. Répond en texte la phrase d'avertissement
// si une dépense du même montant existe à un jour près, sinon 204. Un simple avis : l'enregistrement n'en dépend jamais, les API non plus.
func (s *server) webSimilar(w http.ResponseWriter, r *http.Request, c wctx) error {
	q := r.URL.Query()
	amount, ok := parseExpr(q.Get("amount"))
	amount = math.Round(amount*100) / 100
	day, err := time.ParseInLocation("2006-01-02", q.Get("date"), time.Local)
	if !ok || amount <= 0 || err != nil {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	found, err := s.st.SimilarBills(c.page.P.ID, amount, day.AddDate(0, 0, -1).Unix(), day.AddDate(0, 0, 2).Unix())
	if err != nil {
		return err
	}
	if len(found) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	b, payer := found[0], ""
	if m, ok := memberByID(c.members, b.PayerID); ok {
		payer = m.Name
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if math.Abs(b.Amount-amount) >= 0.005 { // trouvée par le total du ticket, pas par sa part
		_, err = fmt.Fprintf(w, c.page.T("Un ticket de %s semble déjà saisi : « %s », %s, payé par %s. Tu peux enregistrer quand même."),
			money(b.TicketTotal), b.What, strings.ToLower(dayLabel(c.page, time.Unix(b.Timestamp, 0), time.Unix(s.now(), 0))), payer)
		return err
	}
	_, err = fmt.Fprintf(w, c.page.T("Une dépense semble déjà saisie : « %s », %s, payée par %s (%s). Tu peux enregistrer quand même."),
		b.What, strings.ToLower(dayLabel(c.page, time.Unix(b.Timestamp, 0), time.Unix(s.now(), 0))), payer, money(b.Amount))
	return err
}
