package main

// Ce qu'Ardoise ajoute au modèle de Cospend : journal, liens d'invité rattachés à une personne,
// notifications par projet, gestion des mots de passe d'appli.

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

const schema2 = `
CREATE TABLE IF NOT EXISTS journal(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  ts INTEGER NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, what TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS journal_project ON journal(project_id, id);
`

// Colonnes ajoutées après la première version : ALTER échoue si elles existent déjà, ce qui est attendu.
var addedColumns = []string{
	`ALTER TABLE shares ADD COLUMN member_id INTEGER`,
	`ALTER TABLE projects ADD COLUMN ntfy INTEGER NOT NULL DEFAULT 0`,
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema2); err != nil {
		return err
	}
	for _, q := range addedColumns {
		if _, err := s.db.Exec(q); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	return nil
}

type JournalEntry struct {
	Ts                  int64
	Actor, Action, What string
}

func (s *Store) AddJournal(projectID string, ts int64, actor, action, what string) error {
	_, err := s.db.Exec(`INSERT INTO journal(project_id, ts, actor, action, what) VALUES(?,?,?,?,?)`, projectID, ts, actor, action, what)
	return err
}

func (s *Store) Journal(projectID string, limit int) ([]JournalEntry, error) {
	rows, err := s.db.Query(`SELECT ts, actor, action, what FROM journal WHERE project_id=? ORDER BY id DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JournalEntry
	for rows.Next() {
		var e JournalEntry
		if err := rows.Scan(&e.Ts, &e.Actor, &e.Action, &e.What); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ProjectNtfy(projectID string) (bool, error) {
	var on bool
	err := s.db.QueryRow(`SELECT ntfy FROM projects WHERE id=?`, projectID).Scan(&on)
	return on, err
}

func (s *Store) SetProjectNtfy(projectID string, on bool) error {
	_, err := s.db.Exec(`UPDATE projects SET ntfy=? WHERE id=?`, on, projectID)
	return err
}

// Link est un lien d'invité : un jeton secret, un niveau, et la personne du projet qu'il représente.
type Link struct {
	ID       int64
	Token    string
	Label    string
	Level    int
	MemberID *int64
	HasPw    bool // lien importé de Cospend avec un mot de passe : pas de lien MoneyBuster, qui porte « no-pass »
}

func (s *Store) Links(projectID string) ([]Link, error) {
	rows, err := s.db.Query(`SELECT id, user_id, COALESCE(label,''), access_level, member_id, COALESCE(password,'')<>'' FROM shares WHERE project_id=? AND type='l' ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.ID, &l.Token, &l.Label, &l.Level, &l.MemberID, &l.HasPw); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) LinkMember(shareID int64) (*int64, error) {
	var id *int64
	err := s.db.QueryRow(`SELECT member_id FROM shares WHERE id=?`, shareID).Scan(&id)
	return id, err
}

// NewLink crée un lien d'invité au jeton aléatoire de 128 bits.
func (s *Store) NewLink(projectID, label string, level int, memberID *int64) error {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level, label, member_id, manually_added) VALUES(?,'l',?,?,?,?,1)`,
		projectID, hex.EncodeToString(raw), level, label, memberID)
	return err
}

// SetUserShare donne un niveau à un compte sur un projet ; niveau 0 : retire le partage.
func (s *Store) SetUserShare(projectID, userID string, level int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM shares WHERE project_id=? AND type='u' AND user_id=?`, projectID, userID); err != nil {
		return err
	}
	if level > 0 {
		if _, err := tx.Exec(`INSERT INTO shares(project_id, type, user_id, access_level, manually_added) VALUES(?,'u',?,?,1)`, projectID, userID, level); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteShare(projectID string, id int64) error {
	_, err := s.db.Exec(`DELETE FROM shares WHERE project_id=? AND type='l' AND id=?`, projectID, id)
	return err
}

func (s *Store) Users() ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM users ORDER BY lower(id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type AppPassword struct {
	ID      int64
	Label   string
	Created int64
}

func (s *Store) AppPasswords(userID string) ([]AppPassword, error) {
	rows, err := s.db.Query(`SELECT id, label, created FROM app_passwords WHERE user_id=? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppPassword
	for rows.Next() {
		var p AppPassword
		if err := rows.Scan(&p.ID, &p.Label, &p.Created); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAppPassword(userID string, id int64) error {
	_, err := s.db.Exec(`DELETE FROM app_passwords WHERE user_id=? AND id=?`, userID, id)
	return err
}

// RepeatingBills rend, tous projets confondus, les dépenses hors corbeille qui se répètent.
func (s *Store) RepeatingBills() ([]Bill, error) {
	rows, err := s.db.Query(`SELECT project_id, id FROM bills WHERE repeat<>'n' AND deleted=0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	type key struct {
		pid string
		id  int64
	}
	var keys []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.pid, &k.id); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Bill, 0, len(keys))
	for _, k := range keys {
		b, err := s.Bill(k.pid, k.id)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func (s *Store) EmptyTrash(projectID string, now int64) error {
	if _, err := s.db.Exec(`DELETE FROM bills WHERE project_id=? AND deleted<>0`, projectID); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, now, projectID)
	return err
}

// RepeatBill crée l'occurrence suivante et retire la répétition de l'ancienne, d'un seul tenant :
// une écriture à moitié faite recréerait la même occurrence à l'heure suivante.
func (s *Store) RepeatBill(old, next *Bill, owers []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveBill(tx, next, owers); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE bills SET repeat='n', last_changed=? WHERE id=? AND project_id=?`, next.LastChanged, old.ID, old.ProjectID); err != nil {
		return err
	}
	return tx.Commit()
}
