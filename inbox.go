package main

import (
	"math"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Opérations à trier : un programme (le relevé d'Actual Budget) les dépose par l'API avec le jeton d'un compte, et ce
// compte seul les retrouve dans l'écran de tri (actual.go), où il choisit lesquelles deviennent des dépenses.
const schemaInbox = `
-- done : triée. La ligne reste, vidée de son texte, pour qu'un nouveau dépôt ne la propose pas une seconde fois.
CREATE TABLE IF NOT EXISTS inbox(
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL, ext_id TEXT NOT NULL,
  what TEXT NOT NULL, day TEXT NOT NULL, cents INTEGER NOT NULL, category TEXT NOT NULL, done INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(project_id, user_id, ext_id));
`

type inboxItem struct {
	ID       string  `json:"id"`
	What     string  `json:"what"`
	Date     string  `json:"date"`
	Amount   float64 `json:"amount"`
	Category string  `json:"category"`
}

// AddInbox dépose des opérations et rend combien sont nouvelles. Une opération qui attend encore est mise à jour.
func (s *Store) AddInbox(projectID, uid string, items []inboxItem) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	count := func() (n int, err error) {
		err = tx.QueryRow(`SELECT COUNT(*) FROM inbox WHERE project_id=? AND user_id=?`, projectID, uid).Scan(&n)
		return
	}
	before, err := count()
	if err != nil {
		return 0, err
	}
	for _, it := range items {
		if _, err := tx.Exec(`INSERT INTO inbox(project_id, user_id, ext_id, what, day, cents, category) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT DO UPDATE SET what=excluded.what, day=excluded.day, cents=excluded.cents, category=excluded.category WHERE done=0`,
			projectID, uid, it.ID, it.What, it.Date, int64(math.Round(it.Amount*100)), it.Category); err != nil {
			return 0, err
		}
	}
	after, err := count()
	if err != nil {
		return 0, err
	}
	return after - before, tx.Commit()
}

func (s *Store) InboxCount(projectID, uid string) (n int, err error) {
	err = s.db.QueryRow(`SELECT COUNT(*) FROM inbox WHERE project_id=? AND user_id=? AND done=0`, projectID, uid).Scan(&n)
	return
}

// Inbox rend les opérations à trier, les plus anciennes d'abord, un envoi de formulaire au plus.
func (s *Store) Inbox(projectID, uid string) ([]actualRow, error) {
	rows, err := s.db.Query(`SELECT ext_id, what, day, cents, category FROM inbox WHERE project_id=? AND user_id=? AND done=0
		ORDER BY day, ext_id LIMIT ?`, projectID, uid, actualMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []actualRow
	for rows.Next() {
		row, cents := actualRow{N: len(out)}, int64(0)
		if err := rows.Scan(&row.Ext, &row.What, &row.Date, &cents, &row.Category); err != nil {
			return nil, err
		}
		row.Amount = float64(cents) / 100
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) InboxDone(projectID, uid string, rows []actualRow) error {
	for _, row := range rows {
		if _, err := s.db.Exec(`UPDATE inbox SET done=1, what='', category='' WHERE project_id=? AND user_id=? AND ext_id=?`, projectID, uid, row.Ext); err != nil {
			return err
		}
	}
	return nil
}

func (s *server) apiInbox(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if c.share != nil {
		apiError(w, http.StatusForbidden, "a guest link has no inbox, use an app password")
		return nil
	}
	var in struct {
		Items []inboxItem `json:"items"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	refuse := func(msg string) error {
		apiError(w, http.StatusUnprocessableEntity, msg)
		return nil
	}
	if len(in.Items) == 0 || len(in.Items) > actualMax {
		return refuse("items must hold 1 to 300 transactions")
	}
	for i := range in.Items {
		it := &in.Items[i]
		it.What = strings.TrimSpace(it.What)
		_, okDay := parseDay(it.Date)
		if it.ID == "" || len(it.ID) > 100 || !okDay || !(it.Amount >= 0.01 && it.Amount <= 1e9) ||
			utf8.RuneCountInString(it.What) > actualWhatMax || utf8.RuneCountInString(it.Category) > actualWhatMax {
			return refuse("each transaction needs an id (100 bytes at most), a date (YYYY-MM-DD), an amount above zero, and texts of 300 characters at most")
		}
	}
	added, err := s.st.AddInbox(p.ID, c.uid, in.Items)
	if err != nil {
		return err
	}
	waiting, err := s.st.InboxCount(p.ID, c.uid)
	if err != nil {
		return err
	}
	if added > 0 {
		s.push(&p, page{Lang: s.ntfyLang}.Tf("Opérations à trier dans %s : %d", p.Name, waiting))
	}
	writeJSON(w, http.StatusOK, map[string]int{"added": added, "waiting": waiting})
	return nil
}
