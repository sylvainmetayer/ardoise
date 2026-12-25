import java.security.MessageDigest

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
}

// Le moteur et les modèles de lecture de ticket (18 Mo) ne sont pas dans le dépôt : la release ocr-vN les porte,
// compilés par .github/workflows/ocr-moteur.yml. Téléchargés une fois, contrôlés par leur empreinte à chaque
// compilation ; android/ocr/LISEZMOI.md dit comment en changer.
val ocrRelease = "https://github.com/sylvainmetayer/ardoise/releases/download/ocr-v1"
mapOf(
    "libs/onnxruntime-android-1.32.0.aar" to "317c7f29bb208dfc593ebc172faa803b222a187d00a1b6dbbd6f3e2d75edbf21",
    "src/main/assets/ocr/det.ort" to "e87f9c62735df8d1452ba160015a6ea571f18669a41605b1030a7ade27314623",
    "src/main/assets/ocr/rec.ort" to "295347d794ad440e65c947dd7fff21c537993d1828a4267cf89c6a28345c9d3d",
).forEach { (path, expected) ->
    val f = file(path)
    fun sha() = MessageDigest.getInstance("SHA-256").digest(f.readBytes()).joinToString("") { "%02x".format(it) }
    if (!f.exists() || sha() != expected) {
        f.parentFile.mkdirs()
        // Avec des délais : un réseau muet ne doit pas figer Gradle.
        val source = uri("$ocrRelease/${f.name}").toURL().openConnection().apply { connectTimeout = 15_000; readTimeout = 30_000 }
        source.getInputStream().use { input -> f.outputStream().use { input.copyTo(it) } }
        check(sha() == expected) { "$path : empreinte inattendue, fichier refusé" }
    }
}

android {
    namespace = "dev.sylvain.ardoise"
    // Les bibliothèques Compose demandent la version mineure 37.1 au moins.
    compileSdk {
        version = release(37) { minorApiLevel = 2 }
    }

    defaultConfig {
        // Aussi l'adresse de retour de la connexion OpenID Connect (dev.sylvain.ardoise:/oidc) : ne change plus.
        applicationId = "dev.sylvain.ardoise"
        minSdk = 33 // Android 13
        targetSdk = 37
        versionCode = 26
        versionName = "0.15.1"
    }
    // La clé fixe des secrets du dépôt ne signe que la publication : une version s'installe par-dessus la
    // précédente. Sans elle (poste de travail, CI ordinaire), la publication n'est pas signée. L'essai garde
    // la clé du SDK : il ne peut pas remplacer une version publiée.
    val publication = System.getenv("ARDOISE_KEYSTORE")?.takeIf { it.isNotEmpty() }?.let { store ->
        signingConfigs.create("publication") {
            storeFile = file(store)
            storeType = "pkcs12"
            storePassword = System.getenv("ARDOISE_KEYSTORE_PASSWORD")
            keyAlias = "ardoise"
            keyPassword = System.getenv("ARDOISE_KEYSTORE_PASSWORD")
        }
    }
    buildTypes {
        release {
            // R8 : code inutile retiré, APK plus petit et plus rapide. L'appli n'atteint rien par son nom, hors ce
            // que le manifeste déclare ; proguard-rules.pro garde ce que le moteur de lecture de ticket appelle.
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = publication
            // Le moteur de lecture de ticket pèse 3,5 Mo par architecture : la publication ne garde que celle des
            // téléphones (Android 13 au moins, donc 64 bits) ; l'essai garde aussi celle de l'émulateur.
            if (!providers.gradleProperty("essaiR8").isPresent) ndk { abiFilters += "arm64-v8a" }
        }
    }
    // -PessaiR8 : la publication accepte le HTTP du poste comme la version d'essai, pour dérouler l'appli
    // passée par R8 dans l'émulateur. Jamais publié ainsi.
    if (providers.gradleProperty("essaiR8").isPresent) {
        buildTypes.getByName("release").isDebuggable = true
        sourceSets.getByName("release").res.srcDir("src/debug/res")
    }
    buildFeatures { compose = true }
    lint {
        // Typos lit le français comme de l'anglais ; UseKtx demanderait une bibliothèque de plus ;
        // ObsoleteSdkInt veut retirer -v26 du dossier de l'icône, que aapt exige ; ChromeOsAbiSupport réclame
        // l'architecture x86_64 dans la publication, écartée exprès (5 Mo de moteur pour des Chromebook).
        // NewerVersionAvailable et GradleDependency cassaient la CI le jour où une bibliothèque sortait une version :
        // Renovate propose déjà ces mises à jour.
        disable += setOf("Typos", "UseKtx", "ObsoleteSdkInt", "ChromeOsAbiSupport", "NewerVersionAvailable", "GradleDependency")
        warningsAsErrors = true
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    implementation(platform("androidx.compose:compose-bom:2026.12.00"))
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui")
    implementation("androidx.activity:activity-compose:1.13.1")
    // L'aperçu de l'appareil photo et ses images, pour lire un QR code en direct.
    implementation("androidx.camera:camera-camera2:1.7.0")
    implementation("androidx.camera:camera-lifecycle:1.7.0")
    implementation("androidx.camera:camera-view:1.7.0")
    constraints {
        // camera-view amène la 1.1.0, que Google Play signale comme obsolète ; l'appli ne s'en sert pas.
        implementation("androidx.fragment:fragment:1.9.2")
    }
    implementation("com.google.zxing:core:3.6.0") // les QR codes des liens d'invité : les dessiner, en lire un
    // Exécute les modèles de lecture de ticket sur le téléphone : la compilation réduite et sans télémétrie d'android/ocr.
    implementation(files("libs/onnxruntime-android-1.32.0.aar"))

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.11.0") // les ViewModel, sans téléphone
    testImplementation("org.xerial:sqlite-jdbc:3.55.0.0") // le schéma de la base du téléphone, sans téléphone
    testImplementation("org.json:json:20261213") // org.json d'Android n'existe pas dans les tests du poste
}
