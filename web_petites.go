package main

// Petites évolutions du web : calcul dans le montant, pourcentages, rappel des soldes, déplacement d'une dépense.

import (
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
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
	return done(w, r, c.page.Base+"/reglages", "remind")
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
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	toID := r.PostFormValue("to")
	dest, err := s.st.Project(toID)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	level := 0
	if err == nil {
		if level, err = s.st.AccessLevel(c.uid, toID); err != nil {
			return err
		}
	}
	switch {
	case level < levelViewer:
		s.errorPage(w, c.page, http.StatusNotFound, "Projet introuvable", "Ce projet n’existe pas, ou il n’est pas partagé avec toi.")
		return nil
	case level < levelParticipant:
		s.errorPage(w, c.page, http.StatusForbidden, "Action non permise", "Ton accès à ce projet ne permet pas cette action.")
		return nil
	case toID == c.page.P.ID || dest.ArchivedTs != nil:
		s.errorPage(w, c.page, http.StatusUnprocessableEntity, "Déplacement impossible", "Choisis un autre projet, en cours, dans la liste.")
		return nil
	}

	// Personnes : retrouvées par leur nom. Un nom absent ou en double dans la destination refuse tout le déplacement.
	destMembers, err := s.st.Members(toID, 0)
	if err != nil {
		return err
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
	for _, m := range c.members {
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
		s.errorPage(w, c.page, http.StatusUnprocessableEntity, "Déplacement impossible",
			c.page.Tf("Ces personnes manquent dans « %s » (ou y sont en double) : %s. Ajoute-les d’abord : la dépense n’a pas été déplacée.", dest.Name, joinNames(missing, c.page.T("et"))))
		return nil
	}
	if payer == 0 {
		return errors.New("déplacement : payeur introuvable")
	}

	// Catégorie et moyen de paiement : retrouvés par nom, sinon vides.
	nb := Bill{ProjectID: toID, What: b.What, Comment: b.Comment, Amount: b.Amount, Timestamp: b.Timestamp, PayerID: payer,
		PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: s.now()}
	same := func(table string, id int64) (Label, error) {
		from, err := s.st.Labels(c.page.P.ID, table, "a")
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
		return err
	} else {
		nb.CategoryID = l.ID
	}
	if l, err := same("payment_modes", b.PaymentModeID); err != nil {
		return err
	} else if nb.PaymentModeID = l.ID; l.OldID != nil && *l.OldID != "" {
		nb.PaymentMode = *l.OldID
	}

	if err := s.st.MoveBill(c.page.P.ID, b.ID, &nb, owers); err != nil {
		return err
	}
	s.record(c.page.P, c.actor, "moveout", billLine(nb)+" ("+dest.Name+")", true)
	s.record(&dest, c.actor, "movein", billLine(nb)+" ("+c.page.P.Name+")", true)
	s.checkBudget(&dest, nb)
	return done(w, r, "/p/"+url.PathEscape(toID), "moved")
}
