package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
)

// readJSONL lit un fichier d'export (un objet JSON par ligne, voir scripts/export-cospend.sh).
func readJSONL(dir, name string) ([]map[string]any, error) {
	f, err := os.Open(filepath.Join(dir, name+".jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for n := 1; sc.Scan(); n++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("%s.jsonl ligne %d : %w", name, n, err)
		}
		out = append(out, row)
	}
	return out, sc.Err()
}

func rowInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case bool:
		if x {
			return 1
		}
	}
	return 0
}

// ImportCospend remplace tous les projets par ceux de l'export. Les comptes et leurs mots
// de passe d'appli sont gardés. Les identifiants de Cospend sont conservés.
func (s *Store) ImportCospend(dir string, replace bool) (map[string]int, error) {
	tables := map[string][]map[string]any{}
	for _, t := range []string{"projects", "members", "bills", "bill_owers", "categories", "paymentmodes", "shares"} {
		rows, err := readJSONL(dir, t)
		if err != nil {
			return nil, err
		}
		tables[t] = rows
	}
	old := s.pieceFiles(`SELECT file FROM attachments`) // avant la transaction : une seule connexion
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var existing int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM projects`).Scan(&existing); err != nil {
		return nil, err
	}
	if existing > 0 && !replace {
		return nil, errors.New("la base contient déjà des projets : relancer avec -replace pour les remplacer par l'export")
	}
	if _, err := tx.Exec(`DELETE FROM projects`); err != nil { // cascade sur tout le reste
		return nil, err
	}
	users := map[string]bool{}
	user := func(v any) any {
		if id, ok := v.(string); ok && id != "" {
			users[id] = true
			return id
		}
		return nil
	}
	icon := func(v any) any {
		if enc, ok := v.(string); ok {
			if dec, err := url.QueryUnescape(enc); err == nil {
				return dec
			}
		}
		return v
	}
	orDefault := func(v any, def string) any {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
		return def
	}
	counts := map[string]int{}
	for _, r := range tables["projects"] {
		var archived any
		if rowInt(r["archived_ts"]) > 0 {
			archived = rowInt(r["archived_ts"])
		}
		if _, err := tx.Exec(`INSERT INTO projects(`+projectCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			r["id"], r["name"], user(r["user_id"]), r["currency_name"], archived, rowInt(r["deletion_disabled"]),
			orDefault(r["category_sort"], "a"), orDefault(r["payment_mode_sort"], "a"), orDefault(r["auto_export"], "n"),
			rowInt(r["last_changed"])); err != nil {
			return nil, fmt.Errorf("projet %v : %w", r["id"], err)
		}
		counts["projects"]++
	}
	for _, r := range tables["members"] {
		if _, err := tx.Exec(`INSERT INTO members(`+memberCols+`) VALUES(?,?,?,?,?,?,?,?)`,
			r["id"], r["project_id"], r["name"], r["weight"], rowInt(r["activated"]), r["color"], user(r["user_id"]),
			rowInt(r["last_changed"])); err != nil {
			return nil, fmt.Errorf("membre %v : %w", r["id"], err)
		}
		counts["members"]++
	}
	for _, r := range tables["bills"] {
		comment, _ := r["comment"].(string)
		if _, err := tx.Exec(`INSERT INTO bills(`+billCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r["id"], r["project_id"], orDefault(r["what"], ""), comment, r["amount"], rowInt(r["timestamp"]), rowInt(r["payer_id"]),
			rowInt(r["category_id"]), rowInt(r["payment_mode_id"]), orDefault(r["payment_mode"], "n"), orDefault(r["repeat"], "n"),
			rowInt(r["repeat_all_active"]), max(rowInt(r["repeat_frequency"]), 1), rowInt(r["deleted"]), r["repeat_until"],
			rowInt(r["last_changed"])); err != nil {
			return nil, fmt.Errorf("dépense %v : %w", r["id"], err)
		}
		counts["bills"]++
	}
	for _, r := range tables["bill_owers"] {
		// Un bénéficiaire d'une dépense absente de l'export est une ligne orpheline de Cospend : ignorée.
		res, err := tx.Exec(`INSERT OR IGNORE INTO bill_owers(bill_id, member_id) SELECT ?, ? WHERE EXISTS (SELECT 1 FROM bills WHERE id=?)`,
			r["bill_id"], r["member_id"], r["bill_id"])
		if err != nil {
			return nil, fmt.Errorf("bénéficiaire %v : %w", r["id"], err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			counts["bill_owers"]++
		}
	}
	for _, r := range tables["categories"] {
		if _, err := tx.Exec(`INSERT INTO categories(id, project_id, name, color, icon, ord) VALUES(?,?,?,?,?,?)`,
			r["id"], r["project_id"], r["name"], r["color"], icon(r["encoded_icon"]), rowInt(r["order"])); err != nil {
			return nil, fmt.Errorf("catégorie %v : %w", r["id"], err)
		}
		counts["categories"]++
	}
	for _, r := range tables["paymentmodes"] {
		if _, err := tx.Exec(`INSERT INTO payment_modes(id, project_id, old_id, name, color, icon, ord) VALUES(?,?,?,?,?,?,?)`,
			r["id"], r["project_id"], r["old_id"], r["name"], r["color"], icon(r["encoded_icon"]), rowInt(r["order"])); err != nil {
			return nil, fmt.Errorf("moyen de paiement %v : %w", r["id"], err)
		}
		counts["paymentmodes"]++
	}
	for _, r := range tables["shares"] {
		typ, _ := r["type"].(string)
		target, _ := r["user_id"].(string)
		if (typ != "u" && typ != "l") || target == "" {
			continue // groupes, cercles et fédération n'existent pas hors de Nextcloud
		}
		if typ == "u" {
			users[target] = true
		}
		if _, err := tx.Exec(`INSERT INTO shares(id, project_id, type, user_id, access_level, label, password, manually_added) VALUES(?,?,?,?,?,?,?,?)`,
			r["id"], r["project_id"], typ, target, rowInt(r["access_level"]), r["label"], r["password"], rowInt(r["manually_added"])); err != nil {
			return nil, fmt.Errorf("partage %v : %w", r["id"], err)
		}
		counts["shares"]++
	}
	for id := range users {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO users(id) VALUES(?)`, id); err != nil {
			return nil, err
		}
	}
	counts["users"] = len(users)
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.removePieces(old) // les lignes ont suivi les projets remplacés
	return counts, nil
}

type balanceCheck struct {
	Project string
	Members int
	MaxDiff float64
	OK      bool
}

// CheckBalances compare les soldes calculés ici à ceux calculés dans la base de Nextcloud
// par une requête SQL indépendante (balances.jsonl). Tolérance : un millionième.
func (s *Store) CheckBalances(dir string) ([]balanceCheck, error) {
	rows, err := readJSONL(dir, "balances")
	if err != nil {
		return nil, err
	}
	ref := map[string]map[int64]float64{}
	for _, r := range rows {
		pid, _ := r["project_id"].(string)
		if ref[pid] == nil {
			ref[pid] = map[int64]float64{}
		}
		v, _ := r["balance"].(float64)
		ref[pid][rowInt(r["member_id"])] = v
	}
	prows, err := s.db.Query(`SELECT id FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for prows.Next() {
		var id string
		if err := prows.Scan(&id); err != nil {
			prows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	prows.Close()
	for pid := range ref {
		if i := sort.SearchStrings(ids, pid); i == len(ids) || ids[i] != pid {
			return nil, fmt.Errorf("le projet %q a des soldes de référence mais n'a pas été importé", pid)
		}
	}
	var out []balanceCheck
	zero := int64(0)
	for _, pid := range ids {
		members, err := s.Members(pid, 0)
		if err != nil {
			return nil, err
		}
		bills, err := s.Bills(pid, BillFilter{Deleted: &zero})
		if err != nil {
			return nil, err
		}
		got := Balances(members, bills)
		c := balanceCheck{Project: pid, Members: len(members)}
		for id, v := range got {
			c.MaxDiff = math.Max(c.MaxDiff, math.Abs(v-ref[pid][id])) // absent de la référence : aucun mouvement, donc 0
		}
		for id := range ref[pid] {
			if _, ok := got[id]; !ok {
				c.MaxDiff = math.Inf(1) // un membre de la référence manque à l'import
			}
		}
		c.OK = c.MaxDiff < 1e-6
		out = append(out, c)
	}
	return out, nil
}
