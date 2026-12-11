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
    buildFeatures { compose = true }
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
    testImplementation("org.json:json:20260814") // org.json d'Android n'existe pas dans les tests du poste
}
