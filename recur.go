package main

import (
	"log"
	"time"
)

// nextRepeat rend la date de la prochaine occurrence d'une dépense répétée, celles qu'on a choisi de sauter ou
// que le projet a passées aux archives exclues.
func nextRepeat(b Bill) (time.Time, bool) {
	// Un pas en jours saute d'un coup jusqu'à la date : jour par jour, une série de 1970 sautée jusqu'en 2100 prenait
	// des secondes sur chaque page.
	if step := repeatDays(b); step > 0 {
		t := time.Unix(b.Timestamp, 0)
		if to, err := time.Parse("2006-01-02", max(b.RepeatSkip, b.RepeatResume)); err == nil {
			from := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
			if n := int(to.Sub(from).Hours()/24) / step; n > 1 {
				b.Timestamp = t.AddDate(0, 0, (n-1)*step).Unix()
			}
		}
	}
	for range 10000 { // au-delà de tous les mois de 1970 à 2100 : un pas absurde déjà en base ne tourne pas sans fin
		next, ok := stepRepeat(b)
		if day := next.Format("2006-01-02"); !ok || day > b.RepeatSkip && day >= b.RepeatResume {
			return next, ok
		}
		b.RepeatDay, b.Timestamp = wantedDay(b), next.Unix()
	}
	return time.Time{}, false
}

// wantedDay : le jour du mois qu'une répétition au mois ou à l'an vise. Une dépense du 31 passe par le 28 février
// puis revient au 31 : sans lui, elle resterait au 28.
func wantedDay(b Bill) int64 {
	return max(b.RepeatDay, int64(time.Unix(b.Timestamp, 0).Day()))
}

// validSkip borne la date : nextRepeat avance pas à pas jusqu'à elle.
func validSkip(day string) bool {
	t, err := time.Parse("2006-01-02", day)
	return day == "" || err == nil && t.Year() <= 2100
}

// repeatFreq : le pas, dans la borne de toutes les saisies ; plus grand, le calcul de la date déborderait.
func repeatFreq(b Bill) int { return int(min(max(b.RepeatFreq, 1), 1000)) }

// repeatDays : le pas en jours, zéro pour un pas en mois.
func repeatDays(b Bill) int {
	switch b.Repeat {
	case "d":
		return repeatFreq(b)
	case "w":
		return 7 * repeatFreq(b)
	case "b":
		return 14
	}
	return 0
}

// stepRepeat avance d'un pas.
func stepRepeat(b Bill) (time.Time, bool) {
	t := time.Unix(b.Timestamp, 0)
	freq := repeatFreq(b)
	// Le jour voulu, ou le dernier quand le mois est plus court. Cospend, lui, laisse une dépense du 31 au 28 après février.
	addMonths := func(n int) time.Time {
		first := time.Date(t.Year(), t.Month()+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), 0, t.Location())
		last := first.AddDate(0, 1, -1).Day()
		return first.AddDate(0, 0, min(int(wantedDay(b)), last)-1)
	}
	switch b.Repeat {
	case "d", "w", "b":
		return t.AddDate(0, 0, repeatDays(b)), true
	case "s": // le 1er et le 15
		if t.Day() < 15 {
			return t.AddDate(0, 0, 15-t.Day()), true
		}
		return time.Date(t.Year(), t.Month()+1, 1, t.Hour(), t.Minute(), t.Second(), 0, t.Location()), true
	case "m":
		return addMonths(freq), true
	case "y":
		return addMonths(12 * freq), true
	}
	return t, false
}

// monthlyCost ramène une dépense répétée à un montant moyen par mois, en respectant le pas.
// « b » et « s » ignorent le pas, comme nextRepeat.
func monthlyCost(b Bill) float64 {
	const month = 365.25 / 12 // jours
	freq := float64(max(b.RepeatFreq, 1))
	switch b.Repeat {
	case "d":
		return b.Amount * month / freq
	case "w":
		return b.Amount * month / (7 * freq)
	case "b":
		return b.Amount * month / 14
	case "s":
		return b.Amount * 2
	case "m":
		return b.Amount / freq
	case "y":
		return b.Amount / (12 * freq)
	}
	return 0
}

// upcoming rend, par catégorie, ce que les dépenses répétées ajouteront encore au mois en cours.
func upcoming(bills []Bill, now time.Time) map[int64]float64 {
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	end := start.AddDate(0, 1, 0)
	out := map[int64]float64{}
	for _, b := range bills {
		for guard := 0; guard < 1000; guard++ { // la même borne que runRepeats
			next, ok := nextRepeat(b)
			if !ok || !next.Before(end) || (b.RepeatUntil != nil && *b.RepeatUntil != "" && next.Format("2006-01-02") > *b.RepeatUntil) {
				break
			}
			if !next.Before(start) {
				out[b.CategoryID] += b.Amount
			}
			b.RepeatDay, b.Timestamp = wantedDay(b), next.Unix()
		}
	}
	return out
}

// runRepeats crée les occurrences échues, en rattrapant les jours manqués. Comme dans Cospend,
// la nouvelle dépense porte la répétition et l'ancienne la perd.
func (s *server) runRepeats() error {
	bills, err := s.st.RepeatingBills()
	if err != nil {
		return err
	}
	left := map[string]int{} // occurrences que chaque projet peut encore créer pendant ce passage
	for _, b := range bills {
		if _, ok := left[b.ProjectID]; !ok {
			n, err := s.st.CountBills(b.ProjectID, BillFilter{})
			if err != nil {
				return err
			}
			left[b.ProjectID] = int(min(maxRepeats, max(maxRepeatedBills-n, 0)))
		}
		// Une dépense en panne ne doit pas bloquer celles des autres projets.
		n, err := s.repeatBill(b, left[b.ProjectID])
		if left[b.ProjectID] -= n; err != nil {
			log.Printf("répétition de la dépense %d : %v", b.ID, err)
		}
	}
	return nil
}

// maxRepeats borne un passage : une date absurde ou beaucoup de séries en retard ne doivent pas remplir la base d'un coup.
// La suite attend le passage suivant.
const maxRepeats = 1000

// maxRepeatedBills : un projet si gros ne se répète plus. Aucun foyer n'y arrive ; des séries posées par un lien d'invité, si.
var maxRepeatedBills = 5 * int64(maxImportBills) // variable pour les essais

// repeatBill crée au plus limit occurrences et rend leur nombre.
func (s *server) repeatBill(b Bill, limit int) (int, error) {
	p, err := s.st.Project(b.ProjectID)
	if err != nil || p.ArchivedTs != nil {
		return 0, err
	}
	s.st.billMu.Lock()
	defer s.st.billMu.Unlock()
	// Relue : une sortie des archives a pu passer depuis la liste.
	if b, err = s.st.Bill(b.ProjectID, b.ID); err != nil || b.Deleted != 0 {
		return 0, err
	}
	now := s.now()
	today, created := time.Unix(now, 0).Format("2006-01-02"), 0
	for created < limit {
		next, ok := nextRepeat(b)
		day := next.Format("2006-01-02")
		if !ok || day > today || (b.RepeatUntil != nil && *b.RepeatUntil != "" && day > *b.RepeatUntil) {
			break
		}
		owers := b.OwerIDs
		if b.RepeatAllActive != 0 {
			members, err := s.st.Members(b.ProjectID, 0)
			if err != nil {
				return created, err
			}
			owers = nil
			for _, m := range members {
				if m.Activated {
					owers = append(owers, m.ID)
				}
			}
		}
		nb := b
		nb.ID, nb.Timestamp, nb.LastChanged = 0, next.Unix(), now
		nb.RepeatSkip, nb.RepeatResume = "", ""
		// Gardé seulement quand la date a reculé, et pour le mois ou l'an : les autres pas ne s'en servent pas.
		if nb.RepeatDay = wantedDay(b); (b.Repeat != "m" && b.Repeat != "y") || int64(next.Day()) >= nb.RepeatDay {
			nb.RepeatDay = 0
		}
		nb.TicketTotal = 0 // l'occurrence ne vient pas du ticket
		if err := s.st.RepeatBill(&b, &nb, owers); err != nil {
			return created, err
		}
		s.record(&p, "Ardoise", "repeat", billLine(nb), nb.ID, false)
		s.checkBudget(&p, nb)
		nb.OwerIDs = owers
		b, created = nb, created+1
	}
	if created > 0 { // une seule notification, même après un long rattrapage
		s.notify(&p, "Ardoise", "repeat")
	}
	return created, nil
}

// repeatLoop passe au démarrage puis chaque heure : répétitions, puis rappels des soldes.
func (s *server) repeatLoop() {
	for {
		if err := s.runRepeats(); err != nil {
			log.Printf("répétitions : %v", err)
		}
		s.runReminders()
		time.Sleep(time.Hour)
	}
}
