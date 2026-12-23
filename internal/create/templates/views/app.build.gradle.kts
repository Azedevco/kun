plugins {
    id("com.android.application")
}

android {
    namespace = "{{PKG}}"
    compileSdk = 36

    defaultConfig {
        applicationId = "{{PKG}}"
        minSdk = {{MINSDK}}
        targetSdk = 36
        versionCode = 1
        versionName = "1.0"
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

dependencies {
    implementation("androidx.core:core-ktx:1.17.0")
}
