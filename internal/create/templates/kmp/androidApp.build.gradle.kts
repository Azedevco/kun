plugins {
    id("com.android.application")
{{#COMPOSE}}
    id("org.jetbrains.kotlin.plugin.compose")
{{/COMPOSE}}
}

android {
    namespace = "{{PKG}}"
    compileSdk = 37

    defaultConfig {
        applicationId = "{{PKG}}"
        minSdk = {{MINSDK}}
        targetSdk = 36
        versionCode = 1
        versionName = "1.0"
    }
{{#COMPOSE}}

    buildFeatures {
        compose = true
    }
{{/COMPOSE}}

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    implementation(project(":shared"))
{{#COMPOSE}}
    implementation("androidx.activity:activity-compose:1.13.0")
{{/COMPOSE}}
{{^COMPOSE}}
    implementation("androidx.activity:activity-ktx:1.13.0")
{{/COMPOSE}}
}
