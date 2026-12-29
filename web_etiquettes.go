package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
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

var (
	errLabelInvalid = errors.New("nom ou icône refusé")
	errLabelTaken   = errors.New("nom déjà pris")
	errLabelFull    = errors.New("liste pleine")
)

// SaveLabel ajoute (id 0) ou change une catégorie ou un moyen de paiement, avec les règles communes au site et à l'API.
func (s *Store) SaveLabel(projectID, table string, id int64, name, icon string, now int64) error {
	if name == "" || utf8.RuneCountInString(name) > 100 || utf8.RuneCountInString(icon) > 8 {
		return errLabelInvalid
	}
	labels, err := s.Labels(projectID, table, "m")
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
			return errLabelTaken
		}
	}
	if id == 0 {
		if len(labels) >= maxLabels {
			return errLabelFull
		}
		if err := s.AddLabel(projectID, table, Label{Name: &name, Icon: &icon, Color: sp("#808080"), Order: order}); err != nil {
			return err
		}
		return s.touchProject(projectID, now)
	}
	if ok, err := s.UpdateLabel(projectID, table, id, name, icon, now); err != nil || ok {
		return err
	}
	return errNotFound
}

// DeleteLabel retire une catégorie ou un moyen de paiement : ses dépenses (corbeille comprise) repassent à « aucun »
// et sont marquées modifiées, pour que MoneyBuster les relise. Faux s'il n'existe pas.
func (s *Store) DeleteLabel(projectID, table string, id, now int64) (bool, error) {
	s.billMu.Lock()
	defer s.billMu.Unlock()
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
	} else if _, err := tx.Exec(`DELETE FROM budgets WHERE project_id=? AND category_id=?`, projectID, id); err != nil {
		return false, err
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
		err := s.st.SaveLabel(pid, table, id, name, icon, s.now())
		if !errors.Is(err, errNotFound) {
			c.at = seg + "-" + strconv.FormatInt(id, 10)
		}
		switch {
		case errors.Is(err, errLabelInvalid):
			return s.settingsPage(w, c, "listes", http.StatusUnprocessableEntity, c.page.T("Le nom est vide ou trop long, ou l’icône est trop longue."))
		case errors.Is(err, errLabelTaken):
			return s.settingsPage(w, c, "listes", http.StatusUnprocessableEntity, c.page.Tf("Il y a déjà « %s » dans ce projet.", name))
		case errors.Is(err, errLabelFull):
			return s.settingsPage(w, c, "listes", http.StatusUnprocessableEntity, c.page.T("Cette liste est pleine."))
		case errors.Is(err, errNotFound):
			return s.settingsPage(w, c, "listes", http.StatusNotFound, c.page.T("Cette ligne n’existe plus."))
		case err != nil:
			return err
		}
		code := "label-saved"
		if id == 0 {
			code = "label-added"
		}
		return done(w, r, c.page.Base+"/reglages/listes", code+"#liste-"+seg)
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
			return s.settingsPage(w, c, "listes", http.StatusNotFound, c.page.T("Cette ligne n’existe plus."))
		}
		return done(w, r, c.page.Base+"/reglages/listes", "label-removed#liste-"+seg)
	}
}

// webArchive archive le projet (on=1) ou le sort des archives.
func (s *server) webArchive(w http.ResponseWriter, r *http.Request, c wctx) error {
	p, on := *c.page.P, r.PostFormValue("on") == "1"
	if err := s.setArchived(&p, on); err != nil {
		return err
	}
	code := "unarchived"
	if on {
		code = "archived"
	}
	return done(w, r, c.page.Base+"/reglages/projet", code)
}

// setArchived : la même règle pour le site et l'API ; l'archive déjà faite garde sa date, la sortie reprend les répétitions.
func (s *server) setArchived(p *Project, on bool) error {
	now := s.now()
	if on {
		if p.ArchivedTs != nil {
			return nil
		}
		p.ArchivedTs = &now
	} else {
		if p.ArchivedTs != nil {
			if err := s.st.ResumeRepeats(p.ID, time.Unix(now, 0).Format("2006-01-02"), now); err != nil {
				return err
			}
		}
		p.ArchivedTs = nil
	}
	p.LastChanged = now
	return s.st.SaveProject(p, false)
}
