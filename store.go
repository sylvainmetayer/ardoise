package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

// Le schéma suit celui de Cospend (mêmes identifiants, mêmes champs) : l'import
// reprend les lignes telles quelles et l'API Cospend se sert sans conversion.
// Montants et poids restent des REAL comme dans Cospend : des dépenses ont plus
// de deux décimales, les passer en centimes changerait les soldes.
const schema = `
CREATE TABLE IF NOT EXISTS users(
  id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS app_passwords(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  hash TEXT NOT NULL UNIQUE, label TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS projects(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, user_id TEXT, currency_name TEXT,
  archived_ts INTEGER, deletion_disabled INTEGER NOT NULL DEFAULT 0,
  category_sort TEXT NOT NULL DEFAULT 'a', payment_mode_sort TEXT NOT NULL DEFAULT 'a',
  auto_export TEXT NOT NULL DEFAULT 'n', last_changed INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS members(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name TEXT NOT NULL, weight REAL NOT NULL DEFAULT 1, activated INTEGER NOT NULL DEFAULT 1,
  color TEXT, user_id TEXT, last_changed INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS bills(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  what TEXT NOT NULL DEFAULT '', amount REAL NOT NULL, timestamp INTEGER NOT NULL,
  comment TEXT NOT NULL DEFAULT '', payer_id INTEGER NOT NULL,
  category_id INTEGER NOT NULL DEFAULT 0, payment_mode_id INTEGER NOT NULL DEFAULT 0,
  payment_mode TEXT NOT NULL DEFAULT 'n', repeat TEXT NOT NULL DEFAULT 'n',
  repeat_all_active INTEGER NOT NULL DEFAULT 0, repeat_until TEXT,
  repeat_frequency INTEGER NOT NULL DEFAULT 1, deleted INTEGER NOT NULL DEFAULT 0,
  last_changed INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS bills_project ON bills(project_id, deleted, timestamp);
CREATE TABLE IF NOT EXISTS bill_owers(
  bill_id INTEGER NOT NULL REFERENCES bills(id) ON DELETE CASCADE,
  member_id INTEGER NOT NULL, PRIMARY KEY(bill_id, member_id));
CREATE TABLE IF NOT EXISTS categories(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name TEXT, color TEXT, icon TEXT, ord INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS payment_modes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  old_id TEXT, name TEXT, color TEXT, icon TEXT, ord INTEGER NOT NULL DEFAULT 0);
-- type 'u' : user_id = compte ; type 'l' : user_id = jeton du lien public.
CREATE TABLE IF NOT EXISTS shares(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  type TEXT NOT NULL, user_id TEXT NOT NULL, access_level INTEGER NOT NULL DEFAULT 2,
  label TEXT, password TEXT, manually_added INTEGER NOT NULL DEFAULT 0);
`

type Store struct {
	db        *sql.DB
	piecesDir string // dossier des pièces jointes (voir pieces.go) ; vide : pas de pièces, la base est en mémoire
	// billMu : une dépense se lit, se change puis se réécrit en entier. Un geste à la fois, sinon le second efface le premier.
	// À prendre avant la lecture ; dans une demande du réseau, par lockBills.
	billMu sync.Mutex
	path   string // fichier de la base, pour en lire la taille (demo.go)
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	// Une seule connexion : pas de verrou entre écritures, et « :memory: » reste une seule base.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	st := &Store{db: db, path: path}
	if path != ":memory:" {
		st.piecesDir = filepath.Join(filepath.Dir(path), "pieces") // dans le même volume que la base : sauvegardé avec elle
	}
	return st, st.migrate()
}

type Project struct {
	ID, Name                              string
	UserID, CurrencyName                  *string
	ArchivedTs                            *int64
	DeletionDisabled                      bool
	CategorySort, PaymentModeSort, AutoEx string
	LastChanged                           int64
}

type Member struct {
	ID          int64
	ProjectID   string
	Name        string
	Weight      float64
	Activated   bool
	Color       *string
	UserID      *string
	LastChanged int64
}

type Bill struct {
	ID                                   int64
	ProjectID, What, Comment             string
	Amount                               float64
	Timestamp                            int64
	PayerID, CategoryID, PaymentModeID   int64
	PaymentMode, Repeat                  string
	RepeatAllActive, RepeatFreq, Deleted int64
	RepeatUntil                          *string
	LastChanged                          int64
	RepeatSkip                           string  // AAAA-MM-JJ : les échéances jusqu'à ce jour sont sautées ; saveBill l'efface quand le rythme ou la date change
	RepeatResume                         string  // AAAA-MM-JJ : rien d'échu avant ce jour, où le projet est sorti des archives ; saveBill n'y touche pas
	RepeatDay                            int64   // jour du mois voulu quand la date a dû reculer (31 devenu 28) ; 0 sinon ; saveBill l'efface quand le rythme ou la date change
	TicketTotal                          float64 // le total de la saisie découpée dont elle vient, 0 sinon ; ne change qu'à la création
	OwerIDs                              []int64
}

// Label est une catégorie ou un moyen de paiement.
type Label struct {
	ID                int64
	Name, Color, Icon *string
	OldID             *string
	Order             int64
}

type Share struct {
	ID            int64
	ProjectID     string
	Type, UserID  string
	AccessLevel   int
	Label, Passwd *string
	ManuallyAdded bool
}

var errNotFound = errors.New("not found")

const projectCols = `id, name, user_id, currency_name, archived_ts, deletion_disabled, category_sort, payment_mode_sort, auto_export, last_changed`

func scanProject(sc interface{ Scan(...any) error }) (Project, error) {
	var p Project
	err := sc.Scan(&p.ID, &p.Name, &p.UserID, &p.CurrencyName, &p.ArchivedTs, &p.DeletionDisabled,
		&p.CategorySort, &p.PaymentModeSort, &p.AutoEx, &p.LastChanged)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return p, err
}

func (s *Store) Project(id string) (Project, error) {
	return scanProject(s.db.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id=?`, id))
}

// ProjectIDsOf liste les projets que le compte possède ou qu'on lui a partagés.
func (s *Store) ProjectIDsOf(userID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM projects WHERE user_id=?1
		UNION SELECT project_id FROM shares WHERE type='u' AND user_id=?1 ORDER BY 1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// AccessLevel : 4 pour le propriétaire, sinon le niveau du partage, sinon 0.
func (s *Store) AccessLevel(userID, projectID string) (int, error) {
	p, err := s.Project(projectID)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return 0, nil
		}
		return 0, err
	}
	if p.UserID != nil && *p.UserID == userID {
		return 4, nil
	}
	var lvl int
	err = s.db.QueryRow(`SELECT COALESCE(MAX(access_level),0) FROM shares WHERE project_id=? AND type='u' AND user_id=?`,
		projectID, userID).Scan(&lvl)
	return lvl, err
}

func (s *Store) LinkShare(token string) (Share, error) {
	var sh Share
	err := s.db.QueryRow(`SELECT id, project_id, type, user_id, access_level, label, password, manually_added
		FROM shares WHERE type='l' AND user_id=?`, token).
		Scan(&sh.ID, &sh.ProjectID, &sh.Type, &sh.UserID, &sh.AccessLevel, &sh.Label, &sh.Passwd, &sh.ManuallyAdded)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return sh, err
}

func (s *Store) Shares(projectID string) ([]Share, error) {
	rows, err := s.db.Query(`SELECT id, project_id, type, user_id, access_level, label, password, manually_added
		FROM shares WHERE project_id=? ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		var sh Share
		if err := rows.Scan(&sh.ID, &sh.ProjectID, &sh.Type, &sh.UserID, &sh.AccessLevel, &sh.Label, &sh.Passwd, &sh.ManuallyAdded); err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

const memberCols = `id, project_id, name, weight, activated, color, user_id, last_changed`

func scanMember(sc interface{ Scan(...any) error }) (Member, error) {
	var m Member
	err := sc.Scan(&m.ID, &m.ProjectID, &m.Name, &m.Weight, &m.Activated, &m.Color, &m.UserID, &m.LastChanged)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return m, err
}

// Members rend les membres triés par nom ; since > 0 ne garde que ceux modifiés à cette
// seconde ou après (recouvrement voulu : mieux vaut renvoyer un membre deux fois qu'en manquer un).
func (s *Store) Members(projectID string, since int64) ([]Member, error) {
	rows, err := s.db.Query(`SELECT `+memberCols+` FROM members WHERE project_id=? AND last_changed>=? ORDER BY lower(name), id`,
		projectID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Member(projectID string, id int64) (Member, error) {
	return scanMember(s.db.QueryRow(`SELECT `+memberCols+` FROM members WHERE project_id=? AND id=?`, projectID, id))
}

type BillFilter struct {
	Since                              int64 // last_changed > Since quand HasSince
	HasSince                           bool
	Deleted                            *int64 // nil : toutes
	PayerID, CategoryID, PaymentModeID *int64
	PersonID                           *int64 // a payé ou en profite
	From, Before                       int64  // from <= timestamp < Before ; 0 : sans borne
	Search                             string
	Reverse                            bool
	Limit, Offset                      int64
}

func (f BillFilter) where(projectID string, withSince bool) (string, []any) {
	w, args := []string{"project_id=?"}, []any{projectID}
	add := func(cond string, v any) { w, args = append(w, cond), append(args, v) }
	if f.Deleted != nil {
		add("deleted=?", *f.Deleted)
	}
	if f.PayerID != nil {
		add("payer_id=?", *f.PayerID)
	}
	if f.PersonID != nil {
		add("(payer_id=? OR EXISTS(SELECT 1 FROM bill_owers WHERE bill_id=bills.id AND member_id=?))", *f.PersonID)
		args = append(args, *f.PersonID)
	}
	if f.CategoryID != nil {
		add("category_id=?", *f.CategoryID)
	}
	if f.PaymentModeID != nil {
		add("payment_mode_id=?", *f.PaymentModeID)
	}
	if f.From != 0 {
		add("timestamp>=?", f.From)
	}
	if f.Before != 0 {
		add("timestamp<?", f.Before)
	}
	if withSince && f.HasSince {
		add("last_changed>?", f.Since)
	}
	if withSince {
		// Chaque mot doit se trouver quelque part dans la dépense, comme dans l'appli.
		words := strings.Fields(fold(f.Search))
		for _, word := range words[:min(len(words), 20)] { // borne : une adresse démesurée ne fait pas une requête démesurée
			add("instr("+billText+", ?)>0", word)
		}
	}
	return strings.Join(w, " AND "), args
}

// billText : ce que la recherche lit d'une dépense, passé par fold. Les mêmes champs que l'appli (texts, Projet.kt).
var billText = `fold(what || ' ' || comment || ' ' || printf('%.2f', amount)
	|| ' ' || COALESCE((SELECT name FROM members WHERE id=bills.payer_id), '')
	|| ' ' || COALESCE((SELECT name FROM categories WHERE id=bills.category_id AND project_id=bills.project_id), '')
	|| ' ' || COALESCE((SELECT name FROM payment_modes WHERE id=bills.payment_mode_id AND project_id=bills.project_id), '')
	|| ' ' || COALESCE((SELECT group_concat(name, ' ') FROM members WHERE id IN (SELECT member_id FROM bill_owers WHERE bill_id=bills.id)), '')
	|| CASE WHEN category_id=` + strconv.Itoa(categoryReimburse) + ` THEN ' remboursement reimbursement' ELSE '' END)`

var foldAccents = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "á", "a", "ã", "a", "å", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i", "ì", "i", "ñ", "n", "ô", "o", "ö", "o", "ó", "o", "ò", "o", "õ", "o", "ù", "u", "û", "u", "ü", "u", "ú", "u", "ÿ", "y", "ý", "y", ",", ".")

// fold : sans accents ni majuscules, la virgule lue comme un point. « cinema » trouve « Cinéma », « 12,50 » trouve 12.50.
// shortcut: les lettres accentuées d'Europe de l'Ouest seulement, golang.org/x/text s'il en faut d'autres.
func fold(s string) string { return foldAccents.Replace(strings.ToLower(s)) }

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("fold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		s, _ := args[0].(string)
		return fold(s), nil
	})
}

const billCols = `id, project_id, what, comment, amount, timestamp, payer_id, category_id, payment_mode_id,
	payment_mode, repeat, repeat_all_active, repeat_frequency, deleted, repeat_until, last_changed`

// billSel : billCols et le total du ticket, que l'import de Cospend n'écrit pas.
const billSel = billCols + `, ticket_total, repeat_skip, repeat_resume, repeat_day`

func scanBill(sc interface{ Scan(...any) error }) (Bill, error) {
	var b Bill
	err := sc.Scan(&b.ID, &b.ProjectID, &b.What, &b.Comment, &b.Amount, &b.Timestamp, &b.PayerID, &b.CategoryID,
		&b.PaymentModeID, &b.PaymentMode, &b.Repeat, &b.RepeatAllActive, &b.RepeatFreq, &b.Deleted, &b.RepeatUntil, &b.LastChanged, &b.TicketTotal, &b.RepeatSkip, &b.RepeatResume, &b.RepeatDay)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return b, err
}

// SimilarBills rend les dépenses du même montant, ou du même total de ticket, (au demi-centime), datées de from à to (exclu), hors corbeille et hors remboursements ;
// la plus récente d'abord (#64).
func (s *Store) SimilarBills(projectID string, amount float64, from, to int64) ([]Bill, error) {
	rows, err := s.db.Query(`SELECT `+billSel+` FROM bills WHERE project_id=? AND deleted=0 AND category_id<>? AND (ABS(amount-?)<0.005 OR ABS(ticket_total-?)<0.005)
		AND timestamp>=? AND timestamp<? ORDER BY timestamp DESC, id DESC`, projectID, categoryReimburse, amount, amount, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bill
	for rows.Next() {
		b, err := scanBill(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Bills rend les dépenses avec leurs bénéficiaires, par date croissante (décroissante si Reverse).
func (s *Store) Bills(projectID string, f BillFilter) ([]Bill, error) {
	where, args := f.where(projectID, true)
	q := `SELECT ` + billSel + ` FROM bills WHERE ` + where + ` ORDER BY timestamp`
	if f.Reverse {
		q += ` DESC, id DESC`
	} else {
		q += `, id`
	}
	if f.Limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	out := []Bill{}
	idx := map[int64]int{}
	for rows.Next() {
		b, err := scanBill(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		b.OwerIDs = []int64{}
		idx[b.ID] = len(out)
		out = append(out, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Comme Cospend, un bénéficiaire dont le membre n'existe plus est ignoré (jointure).
	orows, err := s.db.Query(`SELECT o.bill_id, o.member_id FROM bill_owers o
		JOIN bills b ON b.id=o.bill_id JOIN members m ON m.id=o.member_id
		WHERE b.project_id=? ORDER BY o.bill_id, o.member_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer orows.Close()
	for orows.Next() {
		var bid, mid int64
		if err := orows.Scan(&bid, &mid); err != nil {
			return nil, err
		}
		if i, ok := idx[bid]; ok {
			out[i].OwerIDs = append(out[i].OwerIDs, mid)
		}
	}
	return out, orows.Err()
}

func (s *Store) Bill(projectID string, id int64) (Bill, error) {
	b, err := scanBill(s.db.QueryRow(`SELECT `+billSel+` FROM bills WHERE project_id=? AND id=?`, projectID, id))
	if err != nil {
		return b, err
	}
	rows, err := s.db.Query(`SELECT o.member_id FROM bill_owers o JOIN members m ON m.id=o.member_id WHERE o.bill_id=? ORDER BY 1`, id)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	b.OwerIDs = []int64{}
	for rows.Next() {
		var mid int64
		if err := rows.Scan(&mid); err != nil {
			return b, err
		}
		b.OwerIDs = append(b.OwerIDs, mid)
	}
	return b, rows.Err()
}

func (s *Store) CountBills(projectID string, f BillFilter) (int64, error) {
	where, args := f.where(projectID, false)
	var n int64
	err := s.db.QueryRow(`SELECT COUNT(*) FROM bills WHERE `+where, args...).Scan(&n)
	return n, err
}

// CountFound compte les dépenses que Bills rendrait sans limite (CountBills, lui, ignore la recherche),
// et en donne le total, remboursements exclus comme dans les statistiques.
func (s *Store) CountFound(projectID string, f BillFilter) (n int64, total float64, err error) {
	where, args := f.where(projectID, true)
	err = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN category_id<>? THEN amount ELSE 0 END),0) FROM bills WHERE `+where,
		append([]any{categoryReimburse}, args...)...).Scan(&n, &total)
	return
}

func (s *Store) BillIDs(projectID string, deleted *int64) ([]int64, error) {
	where, args := BillFilter{Deleted: deleted}.where(projectID, false)
	rows, err := s.db.Query(`SELECT id FROM bills WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) TotalSpent(projectID string) (float64, error) {
	var t float64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(amount),0) FROM bills WHERE project_id=? AND deleted=0`, projectID).Scan(&t)
	return t, err
}

// SaveBill insère (ID 0) ou met à jour une dépense et remplace ses bénéficiaires quand owers n'est pas nil.
func (s *Store) SaveBill(b *Bill, owers []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveBill(tx, b, owers); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveBills enregistre plusieurs dépenses d'un même projet en une transaction : toutes, ou aucune.
func (s *Store) SaveBills(bills []*Bill, owers [][]int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, b := range bills {
		if err := saveBill(tx, b, owers[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func saveBill(tx *sql.Tx, b *Bill, owers []int64) error {
	if b.ID == 0 {
		res, err := tx.Exec(`INSERT INTO bills(project_id, what, comment, amount, timestamp, payer_id, category_id,
			payment_mode_id, payment_mode, repeat, repeat_all_active, repeat_frequency, deleted, repeat_until, last_changed, ticket_total, repeat_skip, repeat_resume, repeat_day)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			b.ProjectID, b.What, b.Comment, b.Amount, b.Timestamp, b.PayerID, b.CategoryID, b.PaymentModeID,
			b.PaymentMode, b.Repeat, b.RepeatAllActive, b.RepeatFreq, b.Deleted, b.RepeatUntil, b.LastChanged, b.TicketTotal, b.RepeatSkip, b.RepeatResume, b.RepeatDay)
		if err != nil {
			return err
		}
		if b.ID, err = res.LastInsertId(); err != nil {
			return err
		}
	} else if _, err := tx.Exec(`UPDATE bills SET what=?, comment=?, amount=?, timestamp=?, payer_id=?, category_id=?,
			payment_mode_id=?, payment_mode=?, repeat=?, repeat_all_active=?, repeat_frequency=?, deleted=?, repeat_until=?,
			last_changed=?, repeat_resume=CASE WHEN deleted=1 AND ?=0 THEN ? ELSE repeat_resume END, repeat_skip=CASE WHEN repeat=? AND repeat_frequency=? AND timestamp=? THEN ? ELSE '' END,
			repeat_day=CASE WHEN repeat=? AND timestamp=? THEN repeat_day ELSE 0 END WHERE id=? AND project_id=?`,
		b.What, b.Comment, b.Amount, b.Timestamp, b.PayerID, b.CategoryID, b.PaymentModeID, b.PaymentMode, b.Repeat,
		b.RepeatAllActive, b.RepeatFreq, b.Deleted, b.RepeatUntil, b.LastChanged,
		// Sortie de la corbeille, une série repart de ce jour : les mois passés dedans ne se créent pas d'un coup.
		b.Deleted, time.Unix(b.LastChanged, 0).Format("2006-01-02"),
		b.Repeat, b.RepeatFreq, b.Timestamp, b.RepeatSkip, b.Repeat, b.Timestamp, b.ID, b.ProjectID); err != nil {
		return err
	}
	if owers != nil {
		if _, err := tx.Exec(`DELETE FROM bill_owers WHERE bill_id=?`, b.ID); err != nil {
			return err
		}
		for _, o := range owers {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO bill_owers(bill_id, member_id) VALUES(?,?)`, b.ID, o); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, b.LastChanged, b.ProjectID)
	return err
}

// State rend une valeur qui change quand une dépense ou une personne change, ou qu'une dépense disparaît.
// shortcut: des secondes pour horloge ; deux modifications d'une même seconde sans changer le nombre de dépenses passent inaperçues, à revoir si ça gêne.
func (s *Store) State(projectID string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT p.last_changed || '-' || (SELECT COALESCE(MAX(last_changed),0) || '-' || COUNT(*) FROM bills WHERE project_id=p.id)
		|| '-' || (SELECT COALESCE(MAX(last_changed),0) FROM members WHERE project_id=p.id) FROM projects p WHERE p.id=?`, projectID).Scan(&v)
	return v, err
}

func (s *Store) DeleteBill(projectID string, id, now int64) error {
	files := s.pieceFiles(`SELECT file FROM attachments WHERE project_id=? AND bill_id=?`, projectID, id)
	if _, err := s.db.Exec(`DELETE FROM bills WHERE project_id=? AND id=?`, projectID, id); err != nil {
		return err
	}
	s.removePieces(files) // la ligne de la pièce est partie avec la dépense (cascade) ; le fichier d'abord orphelin, pas l'inverse
	_, err := s.db.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, now, projectID)
	return err
}

func (s *Store) SaveMember(m *Member) error {
	if m.ID == 0 {
		res, err := s.db.Exec(`INSERT INTO members(project_id, name, weight, activated, color, user_id, last_changed) VALUES(?,?,?,?,?,?,?)`,
			m.ProjectID, m.Name, m.Weight, m.Activated, m.Color, m.UserID, m.LastChanged)
		if err != nil {
			return err
		}
		m.ID, err = res.LastInsertId()
		return err
	}
	_, err := s.db.Exec(`UPDATE members SET name=?, weight=?, activated=?, color=?, user_id=?, last_changed=? WHERE id=? AND project_id=?`,
		m.Name, m.Weight, m.Activated, m.Color, m.UserID, m.LastChanged, m.ID, m.ProjectID)
	return err
}

// MemberHasBills dit si le membre paie ou doit au moins une dépense (corbeille comprise).
func (s *Store) MemberHasBills(id int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM bills WHERE payer_id=?1) + (SELECT COUNT(*) FROM bill_owers WHERE member_id=?1)`, id).Scan(&n)
	return n > 0, err
}

func (s *Store) DeleteMember(projectID string, id int64) error {
	_, err := s.db.Exec(`DELETE FROM members WHERE project_id=? AND id=?`, projectID, id)
	return err
}

func (s *Store) SaveProject(p *Project, create bool) error {
	if create {
		_, err := s.db.Exec(`INSERT INTO projects(`+projectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			p.ID, p.Name, p.UserID, p.CurrencyName, p.ArchivedTs, p.DeletionDisabled, p.CategorySort, p.PaymentModeSort, p.AutoEx, p.LastChanged)
		return err
	}
	_, err := s.db.Exec(`UPDATE projects SET name=?, currency_name=?, archived_ts=?, deletion_disabled=?, category_sort=?,
		payment_mode_sort=?, auto_export=?, last_changed=? WHERE id=?`,
		p.Name, p.CurrencyName, p.ArchivedTs, p.DeletionDisabled, p.CategorySort, p.PaymentModeSort, p.AutoEx, p.LastChanged, p.ID)
	return err
}

func (s *Store) DeleteProject(id string) error {
	files := s.pieceFiles(`SELECT file FROM attachments WHERE project_id=?`, id)
	if _, err := s.db.Exec(`DELETE FROM projects WHERE id=?`, id); err != nil {
		return err
	}
	s.removePieces(files)
	return nil
}

// Labels rend les catégories (table "categories") ou les moyens de paiement ("payment_modes")
// d'un projet, avec l'ordre que demande le tri du projet : a et m gardent l'ordre stocké,
// u classe par nombre de dépenses, r par dépense la plus récente.
func (s *Store) Labels(projectID, table, sort string) ([]Label, error) {
	col, old := "category_id", "NULL"
	if table == "payment_modes" {
		col, old = "payment_mode_id", "old_id"
	} else if table != "categories" {
		return nil, errors.New("table inconnue")
	}
	rows, err := s.db.Query(`SELECT id, name, color, icon, `+old+`, ord FROM `+table+` WHERE project_id=? ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	out := []Label{}
	for rows.Next() {
		var l Label
		if err := rows.Scan(&l.ID, &l.Name, &l.Color, &l.Icon, &l.OldID, &l.Order); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil || (sort != "u" && sort != "r") {
		return out, err
	}
	rank := "COUNT(*)"
	if sort == "r" {
		rank = "MAX(timestamp)"
	}
	rrows, err := s.db.Query(`SELECT `+col+` FROM bills WHERE project_id=? AND deleted=0 GROUP BY `+col+` ORDER BY `+rank+` DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	pos, n := map[int64]int64{}, int64(0)
	for rrows.Next() {
		var id int64
		if err := rrows.Scan(&id); err != nil {
			return nil, err
		}
		pos[id] = n
		n++
	}
	for i := range out {
		if p, ok := pos[out[i].ID]; ok {
			out[i].Order = p
		} else {
			out[i].Order = n
		}
	}
	return out, rrows.Err()
}

func (s *Store) AddLabel(projectID, table string, l Label) error {
	if table == "payment_modes" {
		_, err := s.db.Exec(`INSERT INTO payment_modes(project_id, old_id, name, color, icon, ord) VALUES(?,?,?,?,?,?)`,
			projectID, l.OldID, l.Name, l.Color, l.Icon, l.Order)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO categories(project_id, name, color, icon, ord) VALUES(?,?,?,?,?)`,
		projectID, l.Name, l.Color, l.Icon, l.Order)
	return err
}

func (s *Store) EnsureUser(id string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO users(id) VALUES(?)`, id)
	return err
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// NewAppPassword crée un mot de passe d'appli aléatoire (128 bits) et ne garde que son SHA-256 :
// un jeton de cette entropie n'a pas besoin d'un hachage lent.
func (s *Store) NewAppPassword(userID, label string, now int64) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	if err := s.EnsureUser(userID); err != nil {
		return "", err
	}
	_, err := s.db.Exec(`INSERT INTO app_passwords(user_id, hash, label, created) VALUES(?,?,?,?)`, userID, hashToken(token), label, now)
	return token, err
}

func (s *Store) CheckAppPassword(userID, token string) bool {
	rows, err := s.db.Query(`SELECT hash FROM app_passwords WHERE user_id=?`, userID)
	if err != nil {
		return false
	}
	defer rows.Close()
	want, ok := hashToken(token), false
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil && subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			ok = true
		}
	}
	return ok
}
