package main

import (
	"net/http"
	"os"
)

// Serveur de démonstration ouvert à tous (-demo) : personne n'y est authentifié, donc rien de ce qu'un
// visiteur envoie ne doit pouvoir remplir le disque de l'hôte. Les pièces jointes et l'import de fichier
// sont refusés là où ils arrivent ; le reste (projets, dépenses, personnes) est borné ici, par la taille
// de la base. Les dépenses répétées ne sont pas créées (main.go) : elles multiplieraient les lignes.
const demoMaxBytes = 64 << 20

// size rend la taille de la base sur le disque, journal compris ; zéro pour une base en mémoire.
func (s *Store) size() int64 {
	var n int64
	for _, f := range []string{s.path, s.path + "-wal"} {
		if fi, err := os.Stat(f); err == nil {
			n += fi.Size()
		}
	}
	return n
}

// demoGuard refuse toute écriture quand la base a atteint sa taille maximale : la lecture continue,
// et la remise à zéro périodique de l'hôte rend la place.
func (s *server) demoGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && s.st.size() >= s.demoMax {
			http.Error(w, "La démonstration est pleine : elle sera remise à zéro sous peu. / The demo is full: it will be reset shortly.", http.StatusInsufficientStorage)
			return
		}
		next.ServeHTTP(w, r)
	})
}
