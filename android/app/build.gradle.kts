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
    // L'APK d'essai du workflow est signé par une clé fixe (secrets du dépôt) : il s'installe par-dessus le
    // précédent. Sans elle (poste de travail, PR d'un fork), la clé d'essai du SDK.
    System.getenv("ARDOISE_KEYSTORE")?.takeIf { it.isNotEmpty() }?.let { store ->
        signingConfigs.getByName("debug") {
            storeFile = file(store)
            storeType = "pkcs12"
            storePassword = System.getenv("ARDOISE_KEYSTORE_PASSWORD")
            keyAlias = "ardoise"
            keyPassword = System.getenv("ARDOISE_KEYSTORE_PASSWORD")
        }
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
