#!/usr/bin/env python3
"""Découpe la sortie d'export-cospend.sh (lue sur stdin) en fichiers <table>.jsonl dans le dossier donné.

Les lignes hors section (bannière d'un outil qui relaie la sortie) sont ignorées.
"""
import os
import sys

dest = sys.argv[1]
os.makedirs(dest, mode=0o700, exist_ok=True)
out = None
counts = {}
for line in sys.stdin:
    if line.startswith("##TABLE "):
        if out:
            out.close()
        name = line.split()[1]
        out = open(os.open(os.path.join(dest, name + ".jsonl"), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w")
        counts[name] = 0
    elif out and line.startswith("{"):
        out.write(line)
        counts[name] += 1
if out:
    out.close()
print(" ".join(f"{k}={v}" for k, v in counts.items()))
