#!/bin/sh
# Refait src/og-fr.png et src/og-en.png (1200x630) depuis og/fr.html et og/en.html. Besoin : firefox, python3.
set -eu
cd "$(dirname "$0")/.."
python3 -m http.server 18444 --bind 127.0.0.1 >/dev/null 2>&1 &
srv=$!
trap 'kill $srv' EXIT
sleep 1
for l in fr en; do
  prof=$(mktemp -d)
  printf 'user_pref("layout.css.prefers-color-scheme.content-override", 1);\n' > "$prof/user.js"
  MOZ_HEADLESS=1 firefox --headless --no-remote --profile "$prof" --window-size 1200,630 \
    --screenshot "$PWD/src/og-$l.png" "http://127.0.0.1:18444/og/$l.html"
  rm -rf "$prof"
done
