# Lecture de ticket : moteur et modèles (#7)

L'appli lit un ticket sur le téléphone, sans réseau, avec deux modèles PP-OCRv5 « mobile » (détection des
lignes, lecture en alphabet latin ; Apache 2.0) exécutés par ONNX Runtime (MIT). Ni le moteur ni les modèles
ne sont dans le dépôt : `.github/workflows/ocr-moteur.yml` les fabrique et une étiquette `ocr-vN` les publie
dans une release, d'où `app/build.gradle.kts` les télécharge en contrôlant leur empreinte.

- `Containerfile`, `tel.py` : téléchargent les modèles officiels et les convertissent en ONNX.
- `reglages.json` : la compilation d'ONNX Runtime depuis ses sources, réduite aux opérations des deux modèles
  (3,5 Mo par architecture au lieu de 36) et sans télémétrie (`--no_telemetry` : le paquet publié sur Maven
  Central embarque un client qui envoie des mesures à Microsoft).

Changer de modèle ou de version d'ONNX Runtime : modifier ici, laisser la PR compiler (le résultat est en
pièce jointe du run), fusionner, pousser une étiquette `ocr-vN+1` sur main (ailleurs, le workflow la refuse), puis reporter son nom et les empreintes de
`checksums.txt` dans `app/build.gradle.kts`. `chars.txt` est le dictionnaire du modèle de lecture, un
caractère par ligne ; le workflow échoue s'il ne correspond plus.

Les versions des outils sont figées (image de base, paquets Python, commit d'ONNX Runtime), pas les fichiers
des modèles que PaddleOCR télécharge : deux compilations ne rendent pas forcément les mêmes octets, d'où une
release jamais réécrite et des empreintes reportées à la main.
