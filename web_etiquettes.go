package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Réglages web : archiver un projet, et gérer ses catégories et ses moyens de paiement.

// labelSegments : le bout d'adresse de chaque liste, et sa table.
var labelSegments = map[string]string{"categories": "categories", "moyens": "payment_modes"}

// labelList : une des deux listes de la page des réglages.
type labelList struct {
	Seg, Title, New, Note string
	Rows                  []labelRow
}

type labelRow struct {
	ID         int64
	Name, Icon string
}

const maxLabels = 100 // par projet et par liste

// labelCol rend la colonne des dépenses qui pointe vers la table, ou une erreur si la table n'en est pas une.
func labelCol(table string) (string, error) {
	switch table {
	case "categories":
		return "category_id", nil
	case "payment_modes":
		return "payment_mode_id", nil
	}
	return "", errors.New("table inconnue")
}

// UpdateLabel renomme une catégorie ou un moyen de paiement du projet. Faux s'il n'existe pas.
func (s *Store) UpdateLabel(projectID, table string, id int64, name, icon string, now int64) (bool, error) {
	if _, err := labelCol(table); err != nil {
		return false, err
	}
	res, err := s.db.Exec(`UPDATE `+table+` SET name=?, icon=? WHERE id=? AND project_id=?`, name, icon, id, projectID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	return true, s.touchProject(projectID, now)
}

// DeleteLabel retire une catégorie ou un moyen de paiement : ses dépenses (corbeille comprise) repassent à « aucun »
// et sont marquées modifiées, pour que MoneyBuster les relise. Faux s'il n'existe pas.
func (s *Store) DeleteLabel(projectID, table string, id, now int64) (bool, error) {
	col, err := labelCol(table)
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM `+table+` WHERE id=? AND project_id=?`, id, projectID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	set := col + `=0`
	if table == "payment_modes" {
		set += `, payment_mode='n'`
	}
	if _, err := tx.Exec(`UPDATE bills SET `+set+`, last_changed=? WHERE project_id=? AND `+col+`=?`, now, projectID, id); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, now, projectID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) touchProject(projectID string, now int64) error {
	_, err := s.db.Exec(`UPDATE projects SET last_changed=? WHERE id=?`, now, projectID)
	return err
}

func (s *server) webSaveLabel(seg, table string) whandler {
	return func(w http.ResponseWriter, r *http.Request, c wctx) error {
		pid := c.page.P.ID
		id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
		name, icon := strings.TrimSpace(r.PostFormValue("name")), strings.TrimSpace(r.PostFormValue("icon"))
		if name == "" || utf8.RuneCountInString(name) > 100 || utf8.RuneCountInString(icon) > 8 {
			return s.settingsPage(w, c, http.StatusUnprocessableEntity, c.page.T("Le nom est vide ou trop long, ou l’icône est trop longue."))
		}
		labels, err := s.st.Labels(pid, table, "m")
		if err != nil {
			return err
		}
		// Un projet repris de Cospend peut avoir deux lignes du même nom : changer l'icône de l'une reste possible.
		order, unchanged := int64(0), false
		for _, l := range labels {
			order = max(order, l.Order+1)
			unchanged = unchanged || (l.ID == id && l.Name != nil && *l.Name == name)
		}
		for _, l := range labels {
			if l.Name != nil && *l.Name == name && l.ID != id && !unchanged {
				return s.settingsPage(w, c, http.StatusUnprocessableEntity, c.page.Tf("Il y a déjà « %s » dans ce projet.", name))
			}
		}
		if id == 0 {
			if len(labels) >= maxLabels {
				return s.settingsPage(w, c, http.StatusUnprocessableEntity, c.page.T("Cette liste est pleine."))
			}
			if err := s.st.AddLabel(pid, table, Label{Name: &name, Icon: &icon, Color: sp("#808080"), Order: order}); err != nil {
				return err
			}
			if err := s.st.touchProject(pid, s.now()); err != nil {
				return err
			}
			return done(w, r, c.page.Base+"/reglages", "label-added&ouvert="+seg+"#liste-"+seg)
		}
		ok, err := s.st.UpdateLabel(pid, table, id, name, icon, s.now())
		if err != nil {
			return err
		}
		if !ok {
			return s.settingsPage(w, c, http.StatusNotFound, c.page.T("Cette ligne n’existe plus."))
		}
		return done(w, r, c.page.Base+"/reglages", "label-saved&ouvert="+seg+"#liste-"+seg)
	}
}

func (s *server) webDeleteLabel(seg, table string) whandler {
	return func(w http.ResponseWriter, r *http.Request, c wctx) error {
		id, _ := strconv.ParseInt(r.PathValue("lid"), 10, 64)
		ok, err := s.st.DeleteLabel(c.page.P.ID, table, id, s.now())
		if err != nil {
			return err
		}
		if !ok {
			return s.settingsPage(w, c, http.StatusNotFound, c.page.T("Cette ligne n’existe plus."))
		}
		return done(w, r, c.page.Base+"/reglages", "label-removed&ouvert="+seg+"#liste-"+seg)
	}
}

// webArchive archive le projet (on=1) ou le sort des archives.
func (s *server) webArchive(w http.ResponseWriter, r *http.Request, c wctx) error {
	p, now := *c.page.P, s.now()
	code := "unarchived"
	if r.PostFormValue("on") == "1" {
		code = "archived"
		if p.ArchivedTs != nil { // déjà archivé : la date d'origine reste
			return done(w, r, c.page.Base+"/reglages", code)
		}
		p.ArchivedTs = &now
	} else {
		p.ArchivedTs = nil
	}
	p.LastChanged = now
	if err := s.st.SaveProject(&p, false); err != nil {
		return err
	}
	return done(w, r, c.page.Base+"/reglages", code)
}
