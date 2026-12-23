plugins {
    id("org.jetbrains.kotlin.jvm")
{{#COMPOSE}}
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.compose")
{{/COMPOSE}}
{{^COMPOSE}}
    application
{{/COMPOSE}}
}

dependencies {
    implementation(project(":shared"))
{{#COMPOSE}}
    implementation(compose.desktop.currentOs)
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-swing:1.11.0")
{{/COMPOSE}}
}
{{#COMPOSE}}

compose.desktop {
    application {
        mainClass = "{{PKG}}.MainKt"
    }
}
{{/COMPOSE}}
{{^COMPOSE}}

application {
    mainClass = "{{PKG}}.MainKt"
}
{{/COMPOSE}}
