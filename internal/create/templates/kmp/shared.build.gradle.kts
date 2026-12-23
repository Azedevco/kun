import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("org.jetbrains.kotlin.multiplatform")
    id("com.android.kotlin.multiplatform.library")
{{#COMPOSE}}
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.compose")
{{/COMPOSE}}
}

kotlin {
    android {
        namespace = "{{PKG}}.shared"
        compileSdk = 37
        minSdk = {{MINSDK}}
        compilerOptions {
            jvmTarget = JvmTarget.JVM_17
        }
    }

    jvm()

    sourceSets {
{{#COMPOSE}}
        commonMain.dependencies {
            implementation("org.jetbrains.compose.runtime:runtime:1.12.2")
            implementation("org.jetbrains.compose.foundation:foundation:1.12.2")
            implementation("org.jetbrains.compose.material3:material3:1.9.0")
            implementation("org.jetbrains.compose.ui:ui:1.12.2")
        }
{{/COMPOSE}}
        commonTest.dependencies {
            implementation(kotlin("test"))
        }
    }
}
