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
        versionCode = 1
        versionName = "0.1.0"
    }
    // La clé fixe des secrets du dépôt signe l'APK d'essai et celui de publication : chacun s'installe
    // par-dessus le précédent. Sans elle (poste de travail, PR d'un fork), l'essai prend la clé du SDK et
    // la publication n'est pas signée.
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
        debug { publication?.let { signingConfig = it } }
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

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.11.0") // les ViewModel, sans téléphone
    testImplementation("org.json:json:20260814") // org.json d'Android n'existe pas dans les tests du poste
}
