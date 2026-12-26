// Ardoise : partage de dépenses, compatible avec l'API de Cospend (appli Android MoneyBuster).
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // l'image du conteneur n'a pas forcément la base des fuseaux
)

// version est posée à la compilation des releases (-ldflags -X main.version=…).
var version = "dev"

func usage() {
	fmt.Fprint(os.Stderr, `usage :
  ardoise serve [-db fichier] [-addr :8080] [-client-ip-header nom]
  ardoise import-cospend [-db fichier] [-replace] <dossier d'export>
  ardoise import-project [-db fichier] <compte> <export.json ou .csv>   (base vide : un projet déjà présent est doublé)
  ardoise app-password [-db fichier] <compte> [libellé]
  ardoise version
`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dbPath := fs.String("db", "ardoise.db", "fichier SQLite")
	switch os.Args[1] {
	case "serve":
		addr := fs.String("addr", ":8080", "adresse d'écoute")
		ipHeader := fs.String("client-ip-header", "", "en-tête qui porte l'adresse du client, derrière un proxy de confiance seulement")
		userHeader := fs.String("web-user-header", "", "en-tête où le proxy d'authentification écrit l'identifiant (ex. Remote-User) ; seulement si le proxy l'efface des requêtes des clients")
		devUser := fs.String("dev-user", "", "compte utilisé pour le web sans proxy : essais sur un poste seulement")
		ntfyURL := fs.String("ntfy-url", "", "adresse du sujet ntfy à prévenir (ex. https://ntfy.example/ardoise) ; le jeton vient de ARDOISE_NTFY_TOKEN")
		ntfyLang := fs.String("ntfy-lang", "fr", "langue des phrases des notifications ntfy : fr ou en (les montants gardent le format français)")
		publicURL := fs.String("public-url", "", "adresse d'Ardoise vue du dehors, pour les liens d'invité et de notification")
		oidcIssuer := fs.String("oidc-issuer", "", "fournisseur OpenID Connect pour la connexion de l'appli (ex. https://id.example) ; avec -oidc-client-id")
		oidcClient := fs.String("oidc-client-id", "", "identifiant du client public (PKCE, sans secret) déclaré chez ce fournisseur ; son nom d'utilisateur est le compte Ardoise")
		mcpOAuth := fs.Bool("mcp-oauth", false, "connexion OAuth du serveur MCP, pour les connecteurs de claude.ai ; demande -public-url (https://hôte, sans chemin)")
		tz := fs.String("tz", "Europe/Paris", "fuseau des dates affichées et saisies")
		ocrDir := fs.String("ocr-dir", "", "dossier du moteur et des modèles de lecture de ticket (l'image Docker les porte dans /ocr) : le site lit alors la photo d'un ticket dans le navigateur")
		demo := fs.Bool("demo", false, "serveur de démonstration ouvert à tous : refuse les pièces jointes et l'import de fichier, pour ne rien héberger ni remplir le disque")
		fs.Parse(os.Args[2:])
		loc, err := time.LoadLocation(*tz)
		if err != nil {
			log.Fatalf("fuseau %q inconnu : %v", *tz, err)
		}
		time.Local = loc
		if *ntfyLang != "fr" && *ntfyLang != "en" {
			log.Fatalf("-ntfy-lang %q inconnu : fr ou en", *ntfyLang)
		}
		st := mustOpen(*dbPath)
		srv := newServer(st)
		srv.ipHeader = *ipHeader
		srv.ocrDir = *ocrDir
		srv.userHeader, srv.devUser = *userHeader, *devUser
		srv.ntfyURL, srv.ntfyToken, srv.publicURL = *ntfyURL, os.Getenv("ARDOISE_NTFY_TOKEN"), strings.TrimRight(*publicURL, "/")
		srv.ntfyLang = *ntfyLang
		srv.demo, srv.demoMax = *demo, demoMaxBytes
		if *demo && *ntfyURL != "" {
			log.Fatal("-demo et -ntfy-url ne vont pas ensemble : n'importe quel visiteur ferait partir des notifications")
		}
		if (*oidcIssuer == "") != (*oidcClient == "") {
			log.Fatal("-oidc-issuer et -oidc-client-id vont ensemble")
		}
		if *oidcIssuer != "" {
			if err := checkIssuer(*oidcIssuer); err != nil {
				log.Fatal(err)
			}
		}
		if *mcpOAuth {
			if *demo {
				log.Fatal("-mcp-oauth et -demo ne vont pas ensemble : la démonstration est ouverte à tous")
			}
			if err := checkOAuthURL(srv.publicURL); err != nil {
				log.Fatal(err)
			}
			srv.oauth = true
		}
		srv.oidc = newOIDC(*oidcIssuer, *oidcClient)
		st.sweepPieces()
		handler := srv.routes()
		if *demo {
			handler = srv.demoGuard(handler)
		} else {
			go srv.repeatLoop() // pas en démonstration : chaque dépense répétée en créerait jusqu'à mille par heure
		}
		if *devUser != "" {
			log.Printf("ATTENTION : -dev-user ouvre le web sans authentification, en tant que %s", *devUser)
		}
		log.Printf("ardoise écoute sur %s", *addr)
		log.Fatal((&http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe())
	case "import-cospend":
		replace := fs.Bool("replace", false, "remplacer les projets déjà présents")
		fs.Parse(os.Args[2:])
		if fs.NArg() != 1 {
			usage()
		}
		st := mustOpen(*dbPath)
		counts, err := st.ImportCospend(fs.Arg(0), *replace)
		if err != nil {
			log.Fatalf("import : %v", err)
		}
		keys := make([]string, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("%-14s %d\n", k, counts[k])
		}
		checks, err := st.CheckBalances(fs.Arg(0))
		if err != nil {
			log.Fatalf("contrôle des soldes : %v", err)
		}
		bad := 0
		for _, c := range checks {
			state := "OK"
			if !c.OK {
				state, bad = "ÉCART", bad+1
			}
			fmt.Printf("%-6s %-30s %2d membres, écart max %.2e\n", state, c.Project, c.Members, c.MaxDiff)
		}
		if bad > 0 {
			// Ne pas laisser servir des soldes faux : la base repart vide, l'export est à corriger puis à rejouer.
			if _, err := st.db.Exec(`DELETE FROM projects`); err != nil {
				log.Printf("import non annulé : %v", err)
			}
			log.Fatalf("%d projet(s) dont les soldes diffèrent de Cospend : import annulé", bad)
		}
		fmt.Printf("soldes identiques à Cospend sur %d projets\n", len(checks))
		// Tout ramener dans le fichier principal : qui copie ardoise.db sans son -wal n'emporte sinon qu'une base vide.
		if _, err := st.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			log.Fatal(err)
		}
	case "import-project":
		// Le même fichier que « Importer un projet » du web : pour préparer une base sans serveur lancé.
		fs.Parse(os.Args[2:])
		if fs.NArg() != 2 {
			usage()
		}
		data, err := os.ReadFile(fs.Arg(1))
		if err != nil {
			log.Fatal(err)
		}
		f, ierr := decodeUpload(data, fs.Arg(1))
		if ierr != nil {
			log.Fatalf("import : %v", ierr)
		}
		st := mustOpen(*dbPath)
		if err := st.EnsureUser(fs.Arg(0)); err != nil {
			log.Fatal(err)
		}
		pid, err := st.ImportProject(f, fs.Arg(0), time.Now().Unix())
		if err != nil {
			log.Fatalf("import : %v", err)
		}
		fmt.Println(pid)
	case "app-password":
		fs.Parse(os.Args[2:])
		if fs.NArg() < 1 {
			usage()
		}
		token, err := mustOpen(*dbPath).NewAppPassword(fs.Arg(0), fs.Arg(1), time.Now().Unix())
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(token)
	case "version":
		fmt.Println(version)
	default:
		usage()
	}
}

func mustOpen(path string) *Store {
	st, err := Open(path)
	if err != nil {
		log.Fatalf("ouverture de %s : %v", path, err)
	}
	return st
}
