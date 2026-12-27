package main

import (
	"log"
	"time"
)

// nextRepeat rend la date de la prochaine occurrence d'une dépense répétée, celles qu'on a choisi de sauter exclues.
func nextRepeat(b Bill) (time.Time, bool) {
	for {
		next, ok := stepRepeat(b)
		if !ok || next.Format("2006-01-02") > b.RepeatSkip {
			return next, ok
		}
		b.RepeatDay, b.Timestamp = wantedDay(b), next.Unix()
	}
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

// stepRepeat avance d'un pas.
func stepRepeat(b Bill) (time.Time, bool) {
	t := time.Unix(b.Timestamp, 0)
	freq := int(b.RepeatFreq)
	if freq < 1 {
		freq = 1
	}
	// Le jour voulu, ou le dernier quand le mois est plus court. Cospend, lui, laisse une dépense du 31 au 28 après février.
	addMonths := func(n int) time.Time {
		first := time.Date(t.Year(), t.Month()+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), 0, t.Location())
		last := first.AddDate(0, 1, -1).Day()
		return first.AddDate(0, 0, min(int(wantedDay(b)), last)-1)
	}
	switch b.Repeat {
	case "d":
		return t.AddDate(0, 0, freq), true
	case "w":
		return t.AddDate(0, 0, 7*freq), true
	case "b":
		return t.AddDate(0, 0, 14), true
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
		for guard := 0; guard < 1000; guard++ { // la même borne que repeatBill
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
	for _, b := range bills {
		// Une dépense en panne ne doit pas bloquer celles des autres projets.
		if err := s.repeatBill(b); err != nil {
			log.Printf("répétition de la dépense %d : %v", b.ID, err)
		}
	}
	return nil
}

func (s *server) repeatBill(b Bill) error {
	p, err := s.st.Project(b.ProjectID)
	if err != nil || p.ArchivedTs != nil {
		return err
	}
	now := s.now()
	today, created := time.Unix(now, 0).Format("2006-01-02"), false
	for guard := 0; guard < 1000; guard++ { // borne : une date absurde ne doit pas remplir la base
		next, ok := nextRepeat(b)
		day := next.Format("2006-01-02")
		if !ok || day > today || (b.RepeatUntil != nil && *b.RepeatUntil != "" && day > *b.RepeatUntil) {
			break
		}
		owers := b.OwerIDs
		if b.RepeatAllActive != 0 {
			members, err := s.st.Members(b.ProjectID, 0)
			if err != nil {
				return err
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
		nb.RepeatSkip = ""
		// Gardé seulement quand la date a reculé, et pour le mois ou l'an : les autres pas ne s'en servent pas.
		if nb.RepeatDay = wantedDay(b); (b.Repeat != "m" && b.Repeat != "y") || int64(next.Day()) >= nb.RepeatDay {
			nb.RepeatDay = 0
		}
		nb.TicketTotal = 0 // l'occurrence ne vient pas du ticket
		if err := s.st.RepeatBill(&b, &nb, owers); err != nil {
			return err
		}
		s.record(&p, "Ardoise", "repeat", billLine(nb), nb.ID, false)
		s.checkBudget(&p, nb)
		nb.OwerIDs = owers
		b, created = nb, true
	}
	if created { // une seule notification, même après un long rattrapage
		s.notify(&p, "Ardoise", "repeat")
	}
	return nil
}

// skipMissed saute les occurrences échues d'un projet qu'on sort des archives : la répétition reprend à la prochaine
// date, sans créer d'un coup celles de toute la période. À appeler avant de désarchiver, sinon runRepeats passe devant.
func (s *server) skipMissed(projectID string) error {
	bills, err := s.st.RepeatingBills()
	if err != nil {
		return err
	}
	now := s.now()
	today := time.Unix(now, 0).Format("2006-01-02")
	for _, b := range bills {
		if b.ProjectID != projectID {
			continue
		}
		skip := b.RepeatSkip
		for at := b; ; {
			next, ok := nextRepeat(at)
			day := next.Format("2006-01-02")
			if !ok || day >= today || (b.RepeatUntil != nil && *b.RepeatUntil != "" && day > *b.RepeatUntil) {
				break
			}
			skip, at.RepeatDay, at.Timestamp = day, wantedDay(at), next.Unix()
		}
		if skip == b.RepeatSkip {
			continue
		}
		b.RepeatSkip, b.LastChanged = skip, now
		if _, err := s.st.SetRepeat(&b, b.Repeat); err != nil {
			return err
		}
	}
	return nil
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
