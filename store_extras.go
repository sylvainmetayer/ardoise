package main

// Ce qu'Ardoise ajoute au modèle de Cospend : journal, liens d'invité rattachés à une personne,
// notifications par projet, gestion des mots de passe d'appli.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

const schema2 = `
CREATE TABLE IF NOT EXISTS journal(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  ts INTEGER NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, what TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS journal_project ON journal(project_id, id);
-- Plafond mensuel par catégorie ; notified_* : le dernier seuil (80 ou 100) déjà signalé, et pour quel mois (« 2026-12 »).
CREATE TABLE IF NOT EXISTS budgets(
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE CASCADE,
  amount REAL NOT NULL, notified_month TEXT NOT NULL DEFAULT '', notified_level INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(project_id, category_id));
-- Saisies hors ligne : l'identifiant d'une dépense déjà créée, pour ne pas la créer deux fois si la réponse s'est perdue.
CREATE TABLE IF NOT EXISTS idempotency(
  key TEXT PRIMARY KEY, project_id TEXT NOT NULL, ts INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS idempotency_ts ON idempotency(ts);
-- Pièce jointe d'une dépense (une seule). file : le nom du fichier choisi par le serveur dans le dossier des pièces ; name : le nom d'origine, nettoyé, pour l'affichage.
-- La ligne part avec la dépense (cascade) ; le fichier, lui, est retiré par le code (pieces.go).
CREATE TABLE IF NOT EXISTS attachments(
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  bill_id INTEGER NOT NULL REFERENCES bills(id) ON DELETE CASCADE,
  name TEXT NOT NULL, mime TEXT NOT NULL, size INTEGER NOT NULL, sha256 TEXT NOT NULL, ts INTEGER NOT NULL, file TEXT NOT NULL,
  PRIMARY KEY(project_id, bill_id));
-- Passage d'un compte dans la liste des dépenses d'un projet : prev, le passage précédent, d'où partent les repères « Nouvelle » ; last, le plus récent.
CREATE TABLE IF NOT EXISTS visits(
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL, prev INTEGER NOT NULL, last INTEGER NOT NULL,
  PRIMARY KEY(project_id, user_id));
`

// Colonnes ajoutées après la première version : ALTER échoue si elles existent déjà, ce qui est attendu.
var addedColumns = []string{
	`ALTER TABLE shares ADD COLUMN member_id INTEGER`,
	`ALTER TABLE projects ADD COLUMN ntfy INTEGER NOT NULL DEFAULT 0`,
	// Rappel des soldes par ntfy : '' jamais, 'w' chaque semaine, 'm' chaque mois ; reminded_ts : l'envoi le plus récent.
	`ALTER TABLE projects ADD COLUMN remind TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE projects ADD COLUMN reminded_ts INTEGER NOT NULL DEFAULT 0`,
	// API v1 : la dépense créée avec cette clé, pour la rendre à l'appli qui rejoue sa demande. 0 : pas encore écrite.
	`ALTER TABLE idempotency ADD COLUMN bill_id INTEGER NOT NULL DEFAULT 0`,
	// Journal : la dépense concernée, pour l'historique de sa page. 0 : une autre action, ou une ligne écrite avant cette colonne.
	`ALTER TABLE journal ADD COLUMN bill_id INTEGER NOT NULL DEFAULT 0`,
	// Total du ticket d'une saisie découpée en plusieurs dépenses (« par articles », montants, pourcentages…) ; 0 : dépense seule.
	`ALTER TABLE bills ADD COLUMN ticket_total REAL NOT NULL DEFAULT 0`,
	// Répétition : les échéances jusqu'à ce jour (AAAA-MM-JJ) sont sautées ; '' : aucune.
	`ALTER TABLE bills ADD COLUMN repeat_skip TEXT NOT NULL DEFAULT ''`,
	// Répétition au mois ou à l'an : le jour voulu (29 à 31) quand un mois plus court l'a ramené à son dernier jour ; 0 : le jour de la date.
	`ALTER TABLE bills ADD COLUMN repeat_day INTEGER NOT NULL DEFAULT 0`,
	// Répétition passée à la dépense suivante : le rythme qu'elle avait, qu'un téléphone pas encore synchronisé renvoie.
	`ALTER TABLE bills ADD COLUMN repeat_handed TEXT NOT NULL DEFAULT ''`,
	// Répétition : le jour (AAAA-MM-JJ) où le projet est sorti des archives, rien d'antérieur ne se crée ; '' : jamais archivé.
	`ALTER TABLE bills ADD COLUMN repeat_resume TEXT NOT NULL DEFAULT ''`,
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema2 + schemaInbox); err != nil {
		return err
	}
	for _, q := range addedColumns {
		if _, err := s.db.Exec(q); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	return nil
}

// idempotencyKeep : au-delà, une saisie rejouée serait recréée ; une file restée si longtemps sans envoi est improbable.
const idempotencyKeep = 90 * 24 * 3600

// IdemSeen dit si cet identifiant a déjà servi à créer une dépense.
func (s *Store) IdemSeen(key string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM idempotency WHERE key=?`, key).Scan(&n)
	return n > 0, err
}

// IdemClaim réserve l'identifiant (false : déjà pris) et purge les plus anciens.
func (s *Store) IdemClaim(key, projectID string, now int64) (bool, error) {
	if _, err := s.db.Exec(`DELETE FROM idempotency WHERE ts < ?`, now-idempotencyKeep); err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO idempotency(key, project_id, ts) VALUES(?,?,?)`, key, projectID, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// IdemBill rend la dépense créée avec cette clé, 0 si elle n'est pas (encore) écrite.
func (s *Store) IdemBill(key string) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT bill_id FROM idempotency WHERE key=?`, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// IdemRelease rend l'identifiant quand l'enregistrement a échoué : la personne pourra réessayer.
func (s *Store) IdemRelease(key string) {
	s.db.Exec(`DELETE FROM idempotency WHERE key=?`, key)
}

type JournalEntry struct {
	Ts                  int64
	Actor, Action, What string
}

const maxJournalWhat = 300

// AddJournal : billID est la dépense concernée, 0 si l'action n'en vise pas.
func (s *Store) AddJournal(projectID string, ts int64, actor, action, what string, billID int64) error {
	if r := []rune(what); len(r) > maxJournalWhat { // un libellé de 5 000 caractères, modifié en boucle, remplirait le disque
		what = string(r[:maxJournalWhat]) + "…"
	}
	_, err := s.db.Exec(`INSERT INTO journal(project_id, ts, actor, action, what, bill_id) VALUES(?,?,?,?,?,?)`, projectID, ts, actor, action, what, billID)
	return err
}

// BillJournal rend les lignes du journal d'une dépense, de la plus ancienne à la plus récente.
func (s *Store) BillJournal(projectID string, billID int64) ([]JournalEntry, error) {
	rows, err := s.db.Query(`SELECT ts, actor, action, what FROM journal WHERE project_id=? AND bill_id=? ORDER BY id`, projectID, billID)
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

// visitWindow : tant que le dernier accès date de moins que cela, c'est la même visite (rechargement, retour d'une dépense, suite de la liste).
const visitWindow = 30 * 60

// Visit note l'accès de ce compte à la liste du projet et rend le passage précédent, d'où partent les repères.
// Première visite : maintenant, donc aucun repère. auto : la page s'est rechargée seule (static/live.js), personne n'a
// forcément regardé ; le passage n'est pas noté, pour que les repères soient encore là au retour.
func (s *Store) Visit(projectID, uid string, now int64, auto bool) (prev int64, err error) {
	if auto {
		err = s.db.QueryRow(`SELECT prev FROM visits WHERE project_id=? AND user_id=?`, projectID, uid).Scan(&prev)
		if !errors.Is(err, sql.ErrNoRows) {
			return prev, err
		}
	}
	err = s.db.QueryRow(`INSERT INTO visits(project_id, user_id, prev, last) VALUES(?,?,?,?)
		ON CONFLICT(project_id, user_id) DO UPDATE SET prev=CASE WHEN ?-last >= ? THEN last ELSE prev END, last=?
		RETURNING prev`, projectID, uid, now, now, now, visitWindow, now).Scan(&prev)
	return prev, err
}

// Fresh rend les dépenses que d'autres que uid ont ajoutées ou modifiées depuis since : true si la dépense est née depuis.
func (s *Store) Fresh(projectID, uid string, since int64) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT j.bill_id, MAX(j.action IN ('add','repeat','settle','movein')) FROM journal j
		JOIN bills b ON b.id=j.bill_id AND b.project_id=j.project_id
		WHERE j.project_id=? AND b.deleted=0 AND j.ts>? AND j.actor<>?
		AND j.action IN ('add','repeat','settle','movein','edit','restore') GROUP BY j.bill_id`, projectID, since, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		var born bool
		if err := rows.Scan(&id, &born); err != nil {
			return nil, err
		}
		out[id] = born
	}
	return out, rows.Err()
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

// Spent rend le total des dépenses d'une catégorie entre deux instants, corbeille exclue.
func (s *Store) Spent(projectID string, categoryID, from, to int64) (float64, error) {
	var v float64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(amount),0) FROM bills WHERE project_id=? AND category_id=? AND deleted=0 AND timestamp>=? AND timestamp<?`,
		projectID, categoryID, from, to).Scan(&v)
	return v, err
}

func (s *Store) ProjectRemind(projectID string) (string, error) {
	var every string
	err := s.db.QueryRow(`SELECT remind FROM projects WHERE id=?`, projectID).Scan(&every)
	return every, err
}

// SetProjectRemind change la périodicité du rappel. En l'activant, l'échéance compte depuis maintenant :
// pas de rappel immédiat pour un projet qui n'en avait jamais eu.
func (s *Store) SetProjectRemind(projectID, every string, now int64) error {
	_, err := s.db.Exec(`UPDATE projects SET remind=?1, reminded_ts=CASE WHEN remind='' AND ?1<>'' THEN ?2 ELSE reminded_ts END WHERE id=?3`, every, now, projectID)
	return err
}

type reminder struct {
	ID, Every string
	Last      int64
}

// Reminders rend les projets en cours qui demandent un rappel, avec le dernier envoi.
func (s *Store) Reminders() ([]reminder, error) {
	rows, err := s.db.Query(`SELECT id, remind, reminded_ts FROM projects WHERE remind<>'' AND archived_ts IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reminder
	for rows.Next() {
		var r reminder
		if err := rows.Scan(&r.ID, &r.Every, &r.Last); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) MarkReminded(projectID string, now int64) error {
	_, err := s.db.Exec(`UPDATE projects SET reminded_ts=? WHERE id=?`, now, projectID)
	return err
}

// MoveBill crée la dépense dans son nouveau projet et la retire de l'ancien (sans corbeille), d'un seul tenant.
func (s *Store) MoveBill(fromProject string, id int64, nb *Bill, owers []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveBill(tx, nb, owers); err != nil {
		return err
	}
	// La pièce suit la dépense (avant la suppression de l'ancienne, qui l'emporterait par cascade).
	if _, err := tx.Exec(`UPDATE attachments SET project_id=?, bill_id=? WHERE project_id=? AND bill_id=?`, nb.ProjectID, nb.ID, fromProject, id); err != nil {
		return err
	}
	// Deux demandes en même temps (double appui) : la seconde ne trouve plus la dépense et tout est annulé.
	res, err := tx.Exec(`DELETE FROM bills WHERE project_id=? AND id=? AND deleted=0`, fromProject, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errNotFound
	}
	if _, err := tx.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, nb.LastChanged, fromProject); err != nil {
		return err
	}
	return tx.Commit()
}

// Budgets rend le plafond mensuel de chaque catégorie qui en a un.
func (s *Store) Budgets(projectID string) (map[int64]float64, error) {
	rows, err := s.db.Query(`SELECT category_id, amount FROM budgets WHERE project_id=?
		AND category_id IN (SELECT id FROM categories)`, projectID) // une catégorie retirée avant la 0.16.0 a laissé son plafond
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]float64{}
	for rows.Next() {
		var id int64
		var a float64
		if err := rows.Scan(&id, &a); err != nil {
			return nil, err
		}
		out[id] = a
	}
	return out, rows.Err()
}

// SetBudgets fixe le plafond de chaque catégorie de la liste, ou le retire si elle n'est pas dans caps.
// Changer un plafond efface le seuil déjà signalé, pour que le nouveau soit surveillé de zéro.
func (s *Store) SetBudgets(projectID string, categories []int64, caps map[int64]float64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range categories {
		a, ok := caps[id]
		if !ok {
			_, err = tx.Exec(`DELETE FROM budgets WHERE project_id=? AND category_id=?`, projectID, id)
		} else {
			_, err = tx.Exec(`INSERT INTO budgets(project_id, category_id, amount) VALUES(?,?,?)
				ON CONFLICT(project_id, category_id) DO UPDATE SET
				notified_level=CASE WHEN amount<>excluded.amount THEN 0 ELSE notified_level END, amount=excluded.amount`, projectID, id, a)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkBudget note que le seuil level a été signalé pour ce mois ; faux s'il l'était déjà (ou un seuil plus haut).
func (s *Store) MarkBudget(projectID string, categoryID int64, month string, level int) (bool, error) {
	res, err := s.db.Exec(`UPDATE budgets SET notified_month=?, notified_level=? WHERE project_id=? AND category_id=?
		AND NOT (notified_month=? AND notified_level>=?)`, month, level, projectID, categoryID, month, level)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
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
	// La plus récente d'abord : le loyer du mois passe avant une série de 1970 qui épuiserait le passage (maxRepeats).
	rows, err := s.db.Query(`SELECT project_id, id FROM bills WHERE repeat<>'n' AND deleted=0 ORDER BY timestamp DESC, id`)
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
	s.billMu.Lock()
	defer s.billMu.Unlock()
	files := s.pieceFiles(`SELECT file FROM attachments WHERE project_id=? AND bill_id IN (SELECT id FROM bills WHERE project_id=? AND deleted<>0)`, projectID, projectID)
	if _, err := s.db.Exec(`DELETE FROM bills WHERE project_id=? AND deleted<>0`, projectID); err != nil {
		return err
	}
	s.removePieces(files)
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
	if _, err := tx.Exec(`UPDATE bills SET repeat_handed=repeat, repeat='n', last_changed=? WHERE id=? AND project_id=?`, next.LastChanged, old.ID, old.ProjectID); err != nil {
		return err
	}
	return tx.Commit()
}

// RepeatHanded rend le rythme que la dépense a passé à la suivante, « » si elle ne l'a jamais fait.
func (s *Store) RepeatHanded(projectID string, id int64) (handed string, err error) {
	err = s.db.QueryRow(`SELECT repeat_handed FROM bills WHERE project_id=? AND id=?`, projectID, id).Scan(&handed)
	return handed, err
}

// SetRepeat n'écrit que la répétition de la dépense, et seulement si elle est encore celle que l'appelant a lue (was) :
// sinon le passage horaire l'a déjà donnée à la dépense suivante, et la remettre ici la doublerait. Faux dans ce cas.
// billMu est pris par l'appelant, avant sa lecture.
func (s *Store) SetRepeat(b *Bill, was string) (bool, error) {
	res, err := s.db.Exec(`UPDATE bills SET repeat=?, repeat_until=?, repeat_skip=?, last_changed=? WHERE id=? AND project_id=? AND repeat=? AND deleted=0`,
		b.Repeat, b.RepeatUntil, b.RepeatSkip, b.LastChanged, b.ID, b.ProjectID, was)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	return true, s.touchProject(b.ProjectID, b.LastChanged)
}

// ResumeRepeats fait repartir les dépenses répétées d'un projet au jour donné, corbeille comprise : les échéances
// passées pendant qu'il était archivé ne se créent pas. À appeler avant de le désarchiver, sinon runRepeats passe devant.
func (s *Store) ResumeRepeats(projectID, day string, now int64) error {
	s.billMu.Lock()
	defer s.billMu.Unlock()
	_, err := s.db.Exec(`UPDATE bills SET repeat_resume=?, last_changed=? WHERE project_id=? AND repeat<>'n'`, day, now, projectID)
	return err
}

// Hints : pour les 300 libellés les plus récents du projet qui ont une catégorie, celle de leur dernière dépense,
// en JSON [["libellé en minuscules", catégorie], …] du plus récent au plus ancien. Vide s'il n'y a rien. Les remboursements et les libellés longs n'y sont pas.
func (s *Store) Hints(projectID string) (string, error) {
	// Lus avant les dépenses : la base n'a qu'une connexion, deux lectures imbriquées se bloqueraient.
	// Une dépense découpée par personne s'appelle « Resto (Alice) » : elle compte pour « Resto ».
	var names []string
	ms, err := s.Members(projectID, 0)
	if err != nil {
		return "", err
	}
	for _, m := range ms {
		names = append(names, " ("+strings.ToLower(m.Name)+")")
	}
	rows, err := s.db.Query(`SELECT what, category_id FROM bills WHERE project_id=? AND deleted=0 AND category_id>0 AND length(what)<=200
		ORDER BY timestamp DESC, id DESC LIMIT 3000`, projectID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	// Paires [libellé, catégorie], de la plus récente à la plus ancienne : la page compare sans accents
	// et garde la première, donc l'ordre compte.
	out, seen := [][2]any{}, map[string]bool{}
	for rows.Next() && len(out) < 300 {
		var what string
		var cat int64
		if err := rows.Scan(&what, &cat); err != nil {
			return "", err
		}
		key := strings.ToLower(strings.TrimSpace(what))
		for _, n := range names {
			if strings.HasSuffix(key, n) {
				key = strings.TrimSpace(strings.TrimSuffix(key, n))
				break
			}
		}
		// 60 caractères au plus, comptés sans le nom de la personne.
		if !seen[key] && key != "" && utf8.RuneCountInString(key) <= 60 {
			seen[key] = true
			out = append(out, [2]any{key, cat})
		}
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return "", err
	}
	j, err := json.Marshal(out)
	return string(j), err
}

// BulkSet écrit le payeur, la catégorie et le moyen de paiement de plusieurs dépenses d'un projet en une
// transaction. Ces colonnes seulement : une dépense modifiée ou jetée ailleurs entre la lecture et l'écriture
// garde le reste, et une dépense à la corbeille n'en sort pas. billMu est pris par l'appelant, avant sa lecture.
func (s *Store) BulkSet(projectID string, bills []*Bill, now int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, b := range bills {
		if _, err := tx.Exec(`UPDATE bills SET payer_id=?, category_id=?, payment_mode_id=?, payment_mode=?, last_changed=?
			WHERE id=? AND project_id=? AND deleted=0`, b.PayerID, b.CategoryID, b.PaymentModeID, b.PaymentMode, now, b.ID, projectID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, now, projectID); err != nil {
		return err
	}
	return tx.Commit()
}
