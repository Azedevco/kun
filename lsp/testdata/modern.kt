@file:JvmName("Modern")
package com.example.app

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import java.util.UUID as Id

/** A logger. */
interface Logger { fun log(msg: String) }

sealed interface Shape {
    data class Circle(val r: Double) : Shape
    data class Rect(val w: Double, val h: Double) : Shape
    data object Empty : Shape
}

typealias Handler<T> = suspend (T) -> Unit

context(logger: Logger)
fun area(s: Shape): Double = when (s) {
    is Shape.Circle if s.r > 0 -> 3.14 * s.r * s.r
    is Shape.Rect -> s.w * s.h
    else -> 0.0
}

class Vm {
    val city: StateFlow<String>
        field = MutableStateFlow("")

    fun update(v: String) { city.value = v }
}

enum class Color(val rgb: Int) {
    RED(0xFF0000), GREEN(0x00FF00);
    fun hex() = "#${rgb.toString(16)}"
}

fun String.shout(): String = uppercase() + "!"

val <T> List<T>.second: T get() = this[1]

inline fun <reified T : Any> json(): String {
    val tpl = $$"""{"type": "$${T::class.simpleName}", "price": "$10"}"""
    for ((i, x) in listOf(1, 2).withIndex()) {
        if (i == 0) continue
        println("$i -> ${x * 2}")
    }
    for (k in 0..<10) println(k)
    listOf(1, 2, 3).forEach { n ->
        if (n == 2) return@forEach
    }
    run { val inner = 5; println(inner) }
    listOf(1).map { it + 1 }
    return tpl
}

fun main() {
    val v = Vm()
    v.update("Baku")
    val c = Color.RED
    println(c.hex().shout())
    try { error("x") } catch (e: IllegalStateException) { println(e.message) }
}
