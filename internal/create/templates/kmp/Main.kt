package {{PKG}}
{{#COMPOSE}}

import androidx.compose.ui.window.Window
import androidx.compose.ui.window.application

fun main() = application {
    Window(onCloseRequest = ::exitApplication, title = "{{NAME}}") {
        App()
    }
}
{{/COMPOSE}}
{{^COMPOSE}}

fun main() {
    println(Greeting().greet())
}
{{/COMPOSE}}
