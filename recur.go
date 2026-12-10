package main

import (
	"log"
	"time"
)

// nextRepeat rend la date de la prochaine occurrence d'une dépense répétée.
func nextRepeat(b Bill) (time.Time, bool) {
	t := time.Unix(b.Timestamp, 0)
	freq := int(b.RepeatFreq)
	if freq < 1 {
		freq = 1
	}
	// Même jour du mois, ou le dernier quand le mois est plus court.
	// shortcut: une dépense du 31 glisse au 28 après février et y reste ; Cospend fait de même.
	addMonths := func(n int) time.Time {
		first := time.Date(t.Year(), t.Month()+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), 0, t.Location())
		last := first.AddDate(0, 1, -1).Day()
		return first.AddDate(0, 0, min(t.Day(), last)-1)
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

// runRepeats crée les occurrences échues, en rattrapant les jours manqués. Comme dans Cospend,
// la nouvelle dépense porte la répétition et l'ancienne la perd.
func (s *server) runRepeats() error {
	bills, err := s.st.RepeatingBills()
	if err != nil {
		return err
	}
	now := s.now()
	today := time.Unix(now, 0).Format("2006-01-02")
	for _, b := range bills {
		p, err := s.st.Project(b.ProjectID)
		if err != nil {
			return err
		}
		if p.ArchivedTs != nil {
			continue
		}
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
			if err := s.st.SaveBill(&nb, owers); err != nil {
				return err
			}
			b.Repeat, b.LastChanged = "n", now
			if err := s.st.SaveBill(&b, nil); err != nil {
				return err
			}
			s.record(&p, "Ardoise", "repeat", billLine(nb), true)
			nb.OwerIDs = owers
			b = nb
		}
	}
	return nil
}

// repeatLoop passe au démarrage puis chaque heure.
func (s *server) repeatLoop() {
	for {
		if err := s.runRepeats(); err != nil {
			log.Printf("répétitions : %v", err)
		}
		time.Sleep(time.Hour)
	}
}
