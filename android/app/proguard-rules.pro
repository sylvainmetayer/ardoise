# Le code natif d'ONNX Runtime (lecture de ticket) crée ces classes et appelle leurs méthodes par leur nom :
# R8 ne le voit pas et les retirerait, et la lecture plante.
-keep class ai.onnxruntime.** { *; }
