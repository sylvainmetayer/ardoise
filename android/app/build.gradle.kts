plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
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
        versionCode = 12
        versionName = "0.7.0"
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
            // R8 : code inutile retiré, APK plus petit et plus rapide. Les règles des bibliothèques suffisent :
            // l'appli n'atteint rien par son nom, hors ce que le manifeste déclare.
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
            signingConfig = publication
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
        // ObsoleteSdkInt veut retirer -v26 du dossier de l'icône, que aapt exige.
        disable += setOf("Typos", "UseKtx", "ObsoleteSdkInt")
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
    implementation("androidx.activity:activity-compose:1.13.0")
    // L'aperçu de l'appareil photo et ses images, pour lire un QR code en direct.
    implementation("androidx.camera:camera-camera2:1.7.0")
    implementation("androidx.camera:camera-lifecycle:1.7.0")
    implementation("androidx.camera:camera-view:1.7.0")
    implementation("com.google.zxing:core:3.5.4") // les QR codes des liens d'invité : les dessiner, en lire un

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.11.0") // les ViewModel, sans téléphone
    testImplementation("org.xerial:sqlite-jdbc:3.55.0.0") // le schéma de la base du téléphone, sans téléphone
    testImplementation("org.json:json:20260814") // org.json d'Android n'existe pas dans les tests du poste
}
