package {{PKG}}

import android.os.Bundle
{{#COMPOSE}}
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
{{/COMPOSE}}
{{^COMPOSE}}
import android.view.Gravity
import android.widget.TextView
import androidx.activity.ComponentActivity
{{/COMPOSE}}

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
{{#COMPOSE}}
        enableEdgeToEdge()
        setContent {
            App()
        }
{{/COMPOSE}}
{{^COMPOSE}}
        val view = TextView(this)
        view.text = Greeting().greet()
        view.textSize = 22f
        view.gravity = Gravity.CENTER
        setContentView(view)
{{/COMPOSE}}
    }
}
