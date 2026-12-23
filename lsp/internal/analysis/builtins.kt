package kotlin

/** The root of the Kotlin class hierarchy. Every Kotlin class has Any as a superclass. */
open class Any {
    /** Indicates whether some other object is "equal to" this one. */
    open operator fun equals(other: Any?): Boolean
    /** Returns a hash code value for the object. */
    open fun hashCode(): Int
    /** Returns a string representation of the object. */
    open fun toString(): String
}

/** The type with only one value: the Unit object. Corresponds to `void` in Java. */
object Unit

/** Nothing has no instances. Used to represent "a value that never exists", e.g. a function that always throws. */
class Nothing

/** Represents a value which is either `true` or `false`. */
class Boolean {
    operator fun not(): Boolean
    infix fun and(other: Boolean): Boolean
    infix fun or(other: Boolean): Boolean
    infix fun xor(other: Boolean): Boolean
}

/** Superclass for all platform classes representing numeric values. */
abstract class Number {
    fun toDouble(): Double
    fun toFloat(): Float
    fun toLong(): Long
    fun toInt(): Int
    fun toShort(): Short
    fun toByte(): Byte
}

/** Represents a 32-bit signed integer. */
class Int : Number, Comparable<Int> {
    operator fun plus(other: Int): Int
    operator fun minus(other: Int): Int
    operator fun times(other: Int): Int
    operator fun div(other: Int): Int
    operator fun rem(other: Int): Int
    operator fun rangeTo(other: Int): IntRange
    operator fun rangeUntil(other: Int): IntRange
    infix fun shl(bitCount: Int): Int
    infix fun shr(bitCount: Int): Int
    infix fun and(other: Int): Int
    infix fun or(other: Int): Int
    fun toString(radix: Int): String
    fun coerceIn(minimumValue: Int, maximumValue: Int): Int
    fun coerceAtLeast(minimumValue: Int): Int
    fun coerceAtMost(maximumValue: Int): Int
    override fun compareTo(other: Int): Int
}
/** Represents a 64-bit signed integer. */
class Long : Number, Comparable<Long>
/** Represents a 16-bit signed integer. */
class Short : Number
/** Represents an 8-bit signed integer. */
class Byte : Number
/** Represents a double-precision 64-bit IEEE 754 floating point number. */
class Double : Number, Comparable<Double> {
    fun isNaN(): Boolean
    fun roundToInt(): Int
}
/** Represents a single-precision 32-bit IEEE 754 floating point number. */
class Float : Number
/** Represents a 16-bit Unicode character. */
class Char : Comparable<Char> {
    val code: Int
    fun isDigit(): Boolean
    fun isLetter(): Boolean
    fun isWhitespace(): Boolean
    fun uppercaseChar(): Char
    fun lowercaseChar(): Char
    fun digitToInt(): Int
}
/** An unsigned 32-bit integer. */
@JvmInline value class UInt
/** An unsigned 64-bit integer. */
@JvmInline value class ULong

/** Classes which inherit from this interface have a defined total ordering between their instances. */
interface Comparable<in T> {
    operator fun compareTo(other: T): Int
}

/** A readable sequence of `Char` values. */
interface CharSequence {
    val length: Int
    operator fun get(index: Int): Char
}

/** The String class represents character strings. All string literals in Kotlin programs are instances of this class. */
class String : Comparable<String>, CharSequence {
    override val length: Int
    operator fun plus(other: Any?): String
    fun uppercase(): String
    fun lowercase(): String
    fun trim(): String
    fun trimIndent(): String
    fun trimMargin(marginPrefix: String = "|"): String
    fun split(vararg delimiters: String, ignoreCase: Boolean = false, limit: Int = 0): List<String>
    fun lines(): List<String>
    fun substring(startIndex: Int, endIndex: Int = length): String
    fun startsWith(prefix: String, ignoreCase: Boolean = false): Boolean
    fun endsWith(suffix: String, ignoreCase: Boolean = false): Boolean
    fun contains(other: CharSequence, ignoreCase: Boolean = false): Boolean
    fun replace(oldValue: String, newValue: String, ignoreCase: Boolean = false): String
    fun indexOf(string: String, startIndex: Int = 0, ignoreCase: Boolean = false): Int
    fun isEmpty(): Boolean
    fun isNotEmpty(): Boolean
    fun isBlank(): Boolean
    fun isNotBlank(): Boolean
    fun toInt(): Int
    fun toIntOrNull(): Int?
    fun toLong(): Long
    fun toDouble(): Double
    fun toDoubleOrNull(): Double?
    fun toBoolean(): Boolean
    fun padStart(length: Int, padChar: Char = ' '): String
    fun padEnd(length: Int, padChar: Char = ' '): String
    fun repeat(n: Int): String
    fun reversed(): String
    fun format(vararg args: Any?): String
    fun toCharArray(): CharArray
    fun first(): Char
    fun last(): Char
    fun take(n: Int): String
    fun drop(n: Int): String
    fun removePrefix(prefix: CharSequence): String
    fun removeSuffix(suffix: CharSequence): String
    fun encodeToByteArray(): ByteArray
    override fun compareTo(other: String): Int
}

/** The common base class of all errors and exceptions. */
open class Throwable(open val message: String? = null, open val cause: Throwable? = null) {
    fun printStackTrace()
    fun stackTraceToString(): String
}
open class Exception(message: String? = null) : Throwable
open class Error(message: String? = null) : Throwable
open class RuntimeException(message: String? = null) : Exception
open class IllegalArgumentException(message: String? = null) : RuntimeException
open class IllegalStateException(message: String? = null) : RuntimeException
open class IndexOutOfBoundsException(message: String? = null) : RuntimeException
open class UnsupportedOperationException(message: String? = null) : RuntimeException
open class NullPointerException(message: String? = null) : RuntimeException
open class ArithmeticException(message: String? = null) : RuntimeException
open class NumberFormatException(message: String? = null) : IllegalArgumentException
class NoSuchElementException(message: String? = null) : RuntimeException
class ConcurrentModificationException(message: String? = null) : RuntimeException
class NotImplementedError(message: String = "An operation is not implemented.") : Error

/** Represents an array. Arrays are created with [arrayOf] or [Array] constructor. */
class Array<T>(val size: Int, init: (Int) -> T) {
    operator fun get(index: Int): T
    operator fun set(index: Int, value: T)
    operator fun iterator(): Iterator<T>
}
class IntArray(val size: Int)
class CharArray(val size: Int)
class ByteArray(val size: Int)
class LongArray(val size: Int)
class DoubleArray(val size: Int)
class BooleanArray(val size: Int)

/** A range of values of type Int. */
class IntRange(start: Int, endInclusive: Int) : Iterable<Int> {
    val first: Int
    val last: Int
    infix fun step(step: Int): IntProgression
    fun reversed(): IntProgression
}
class IntProgression : Iterable<Int>
class CharRange : Iterable<Char>

/** Represents a generic pair of two values. */
data class Pair<out A, out B>(val first: A, val second: B) {
    fun toList(): List<A>
}
/** Represents a triad of values. */
data class Triple<out A, out B, out C>(val first: A, val second: B, val third: C)
/** Creates a tuple of type [Pair] from this and [that]. */
infix fun <A, B> A.to(that: B): Pair<A, B>

/** A discriminated union that encapsulates a successful outcome with a value of type T or a failure with an arbitrary Throwable exception. */
@JvmInline value class Result<out T> {
    val isSuccess: Boolean
    val isFailure: Boolean
    fun getOrNull(): T?
    fun exceptionOrNull(): Throwable?
    fun getOrThrow(): T
    fun getOrDefault(defaultValue: T): T
}
/** Calls the specified function [block] and returns its encapsulated result if invocation was successful, catching any Throwable exception. */
inline fun <R> runCatching(block: () -> R): Result<R>

/** Represents a value with lazy initialization. */
interface Lazy<out T> {
    val value: T
    fun isInitialized(): Boolean
}
/** Creates a new instance of the [Lazy] that uses the specified initialization function [initializer]. */
fun <T> lazy(initializer: () -> T): Lazy<T>

/** Marks the annotated declaration as deprecated. */
annotation class Deprecated(val message: String, val replaceWith: ReplaceWith = ReplaceWith(""), val level: DeprecationLevel = DeprecationLevel.WARNING)
annotation class ReplaceWith(val expression: String, vararg val imports: String)
enum class DeprecationLevel { WARNING, ERROR, HIDDEN }
/** Suppresses the given compilation warnings in the annotated element. */
annotation class Suppress(vararg val names: String)
/** Instructs the Kotlin compiler to generate a JVM class name for the file. */
annotation class JvmName(val name: String)
annotation class JvmStatic
annotation class JvmOverloads
annotation class JvmField
annotation class JvmInline
annotation class Throws(vararg val exceptionClasses: KClass<out Throwable>)
annotation class OptIn(vararg val markerClass: KClass<out Annotation>)
annotation class PublishedApi
annotation class DslMarker
interface Annotation
/** Represents a class and provides introspection capabilities. */
interface KClass<T : Any> {
    val simpleName: String?
    val qualifiedName: String?
    fun isInstance(value: Any?): Boolean
}

// ---- scope functions ----

/** Calls the specified function [block] with `this` value as its argument and returns its result. */
inline fun <T, R> T.let(block: (T) -> R): R
/** Calls the specified function [block] with `this` value as its receiver and returns `this` value. */
inline fun <T> T.apply(block: T.() -> Unit): T
/** Calls the specified function [block] with `this` value as its argument and returns `this` value. */
inline fun <T> T.also(block: (T) -> Unit): T
/** Calls the specified function [block] with `this` value as its receiver and returns its result. */
inline fun <T, R> T.run(block: T.() -> R): R
/** Calls the specified function [block] and returns its result. */
inline fun <R> run(block: () -> R): R
/** Calls the specified function [block] with the given [receiver] as its receiver and returns its result. */
inline fun <T, R> with(receiver: T, block: T.() -> R): R
/** Returns `this` value if it satisfies the given [predicate] or `null`, if it doesn't. */
inline fun <T> T.takeIf(predicate: (T) -> Boolean): T?
/** Returns `this` value if it does not satisfy the given [predicate] or `null`, if it does. */
inline fun <T> T.takeUnless(predicate: (T) -> Boolean): T?
/** Executes the given function [action] specified number of [times]. */
inline fun repeat(times: Int, action: (Int) -> Unit)

// ---- preconditions ----

/** Throws an [IllegalArgumentException] if the [value] is false. */
inline fun require(value: Boolean, lazyMessage: () -> Any = { "Failed requirement." })
/** Throws an [IllegalArgumentException] if the [value] is null. Otherwise returns the not null value. */
inline fun <T : Any> requireNotNull(value: T?, lazyMessage: () -> Any = { "Required value was null." }): T
/** Throws an [IllegalStateException] if the [value] is false. */
inline fun check(value: Boolean, lazyMessage: () -> Any = { "Check failed." })
/** Throws an [IllegalStateException] if the [value] is null. Otherwise returns the not null value. */
inline fun <T : Any> checkNotNull(value: T?, lazyMessage: () -> Any = { "Required value was null." }): T
/** Throws an [IllegalStateException] with the given [message]. */
fun error(message: Any): Nothing
/** Always throws [NotImplementedError] stating that operation is not implemented. */
fun TODO(reason: String = ""): Nothing

// ---- io ----

/** Prints the given [message] and the line separator to the standard output stream. */
fun println(message: Any? = null)
/** Prints the given [message] to the standard output stream. */
fun print(message: Any?)
/** Reads a line of input from the standard input stream. Returns null if EOF has been reached. */
fun readlnOrNull(): String?
/** Reads a line of input from the standard input stream. */
fun readln(): String

// ---- collections ----

/** Classes that inherit from this interface can be represented as a sequence of elements that can be iterated over. */
interface Iterable<out T> {
    operator fun iterator(): Iterator<T>
}
interface Iterator<out T> {
    operator fun next(): T
    operator fun hasNext(): Boolean
}
/** A generic collection of elements. */
interface Collection<out E> : Iterable<E> {
    val size: Int
    fun isEmpty(): Boolean
    fun isNotEmpty(): Boolean
    operator fun contains(element: E): Boolean
}
/** A generic ordered collection of elements. Methods in this interface support only read-only access to the list. */
interface List<out E> : Collection<E> {
    operator fun get(index: Int): E
    fun indexOf(element: E): Int
    fun subList(fromIndex: Int, toIndex: Int): List<E>
    fun first(): E
    fun last(): E
    fun firstOrNull(): E?
    fun lastOrNull(): E?
    fun getOrNull(index: Int): E?
    fun getOrElse(index: Int, defaultValue: (Int) -> E): E
    val indices: IntRange
    val lastIndex: Int
}
/** A generic ordered collection of elements that supports adding and removing elements. */
interface MutableList<E> : List<E> {
    fun add(element: E): Boolean
    fun addAll(elements: Collection<E>): Boolean
    fun remove(element: E): Boolean
    fun removeAt(index: Int): E
    fun removeIf(predicate: (E) -> Boolean): Boolean
    fun clear()
    operator fun set(index: Int, element: E): E
    fun sort()
    fun shuffle()
}
/** A generic unordered collection of elements that does not support duplicate elements. */
interface Set<out E> : Collection<E>
interface MutableSet<E> : Set<E> {
    fun add(element: E): Boolean
    fun remove(element: E): Boolean
    fun clear()
}
/** A collection that holds pairs of objects (keys and values) and supports efficiently retrieving the value corresponding to each key. */
interface Map<K, out V> {
    val size: Int
    val keys: Set<K>
    val values: Collection<V>
    val entries: Set<Map.Entry<K, V>>
    operator fun get(key: K): V?
    fun getOrDefault(key: K, defaultValue: V): V
    fun containsKey(key: K): Boolean
    fun containsValue(value: V): Boolean
    fun isEmpty(): Boolean
    fun isNotEmpty(): Boolean
    interface Entry<out K, out V> {
        val key: K
        val value: V
    }
}
interface MutableMap<K, V> : Map<K, V> {
    fun put(key: K, value: V): V?
    fun remove(key: K): V?
    fun putAll(from: Map<K, V>)
    fun getOrPut(key: K, defaultValue: () -> V): V
    fun clear()
    operator fun set(key: K, value: V)
}
class ArrayList<E> : MutableList<E>
class HashMap<K, V> : MutableMap<K, V>
class LinkedHashMap<K, V> : MutableMap<K, V>
class HashSet<E> : MutableSet<E>
class LinkedHashSet<E> : MutableSet<E>
/** A sequence that returns values through its iterator. Sequences are evaluated lazily. */
interface Sequence<out T> {
    operator fun iterator(): Iterator<T>
}

/** Returns a new read-only list of given elements. */
fun <T> listOf(vararg elements: T): List<T>
/** Returns a new read-only list either of single given element, if it is not null, or empty list if the element is null. */
fun <T : Any> listOfNotNull(vararg elements: T?): List<T>
/** Returns a new [MutableList] with the given elements. */
fun <T> mutableListOf(vararg elements: T): MutableList<T>
/** Creates a new [ArrayList] with the given elements. */
fun <T> arrayListOf(vararg elements: T): ArrayList<T>
/** Returns an empty read-only list. */
fun <T> emptyList(): List<T>
/** Returns a new read-only set with the given elements. */
fun <T> setOf(vararg elements: T): Set<T>
fun <T> mutableSetOf(vararg elements: T): MutableSet<T>
fun <T> emptySet(): Set<T>
/** Returns a new read-only map with the specified contents, given as a list of pairs where the first value is the key and the second is the value. */
fun <K, V> mapOf(vararg pairs: Pair<K, V>): Map<K, V>
fun <K, V> mutableMapOf(vararg pairs: Pair<K, V>): MutableMap<K, V>
fun <K, V> hashMapOf(vararg pairs: Pair<K, V>): HashMap<K, V>
fun <K, V> emptyMap(): Map<K, V>
/** Returns an array containing the specified elements. */
fun <T> arrayOf(vararg elements: T): Array<T>
fun intArrayOf(vararg elements: Int): IntArray
/** Builds a new read-only List by populating a MutableList using the given [builderAction]. */
inline fun <E> buildList(builderAction: MutableList<E>.() -> Unit): List<E>
inline fun <E> buildSet(builderAction: MutableSet<E>.() -> Unit): Set<E>
inline fun <K, V> buildMap(builderAction: MutableMap<K, V>.() -> Unit): Map<K, V>
/** Builds a new string by populating a newly created StringBuilder using the provided [builderAction] and then converting it to String. */
inline fun buildString(builderAction: StringBuilder.() -> Unit): String
/** Returns a sequence that yields values one by one using the [block]. */
fun <T> sequence(block: suspend SequenceScope<T>.() -> Unit): Sequence<T>
fun <T> sequenceOf(vararg elements: T): Sequence<T>
fun <T : Any> generateSequence(seed: T?, nextFunction: (T) -> T?): Sequence<T>
class SequenceScope<in T> {
    suspend fun yield(value: T)
}

/** A mutable sequence of characters. */
class StringBuilder : CharSequence {
    fun append(value: Any?): StringBuilder
    fun appendLine(value: Any? = ""): StringBuilder
    fun insert(index: Int, value: Any?): StringBuilder
    fun clear(): StringBuilder
    override fun toString(): String
}

/** Returns a list containing the results of applying the given [transform] function to each element in the original collection. */
inline fun <T, R> Iterable<T>.map(transform: (T) -> R): List<R>
inline fun <T, R> Iterable<T>.mapIndexed(transform: (index: Int, T) -> R): List<R>
inline fun <T, R : Any> Iterable<T>.mapNotNull(transform: (T) -> R?): List<R>
inline fun <T, R> Iterable<T>.flatMap(transform: (T) -> Iterable<R>): List<R>
/** Returns a list containing only elements matching the given [predicate]. */
inline fun <T> Iterable<T>.filter(predicate: (T) -> Boolean): List<T>
inline fun <T> Iterable<T>.filterNot(predicate: (T) -> Boolean): List<T>
fun <T : Any> Iterable<T?>.filterNotNull(): List<T>
inline fun <reified R> Iterable<*>.filterIsInstance(): List<R>
/** Performs the given [action] on each element. */
inline fun <T> Iterable<T>.forEach(action: (T) -> Unit)
inline fun <T> Iterable<T>.forEachIndexed(action: (index: Int, T) -> Unit)
inline fun <T> Iterable<T>.any(predicate: (T) -> Boolean = { true }): Boolean
inline fun <T> Iterable<T>.all(predicate: (T) -> Boolean): Boolean
inline fun <T> Iterable<T>.none(predicate: (T) -> Boolean = { true }): Boolean
inline fun <T> Iterable<T>.count(predicate: (T) -> Boolean = { true }): Int
inline fun <T> Iterable<T>.find(predicate: (T) -> Boolean): T?
inline fun <T> Iterable<T>.first(predicate: (T) -> Boolean): T
inline fun <T> Iterable<T>.firstOrNull(predicate: (T) -> Boolean): T?
inline fun <T, K> Iterable<T>.groupBy(keySelector: (T) -> K): Map<K, List<T>>
inline fun <T, K, V> Iterable<T>.associate(transform: (T) -> Pair<K, V>): Map<K, V>
inline fun <T, K> Iterable<T>.associateBy(keySelector: (T) -> K): Map<K, T>
inline fun <K, V> Iterable<K>.associateWith(valueSelector: (K) -> V): Map<K, V>
inline fun <T, R : Comparable<R>> Iterable<T>.sortedBy(selector: (T) -> R?): List<T>
inline fun <T, R : Comparable<R>> Iterable<T>.sortedByDescending(selector: (T) -> R?): List<T>
inline fun <T, R : Comparable<R>> Iterable<T>.maxByOrNull(selector: (T) -> R): T?
inline fun <T, R : Comparable<R>> Iterable<T>.minByOrNull(selector: (T) -> R): T?
inline fun <T> Iterable<T>.sumOf(selector: (T) -> Int): Int
inline fun <T, R> Iterable<T>.fold(initial: R, operation: (acc: R, T) -> R): R
inline fun <S, T : S> Iterable<T>.reduce(operation: (acc: S, T) -> S): S
inline fun <T> Iterable<T>.partition(predicate: (T) -> Boolean): Pair<List<T>, List<T>>
fun <T : Comparable<T>> Iterable<T>.sorted(): List<T>
fun <T> Iterable<T>.reversed(): List<T>
fun <T> Iterable<T>.distinct(): List<T>
fun <T> Iterable<T>.toList(): List<T>
fun <T> Iterable<T>.toMutableList(): MutableList<T>
fun <T> Iterable<T>.toSet(): Set<T>
fun <T> Iterable<T>.asSequence(): Sequence<T>
fun <T> Iterable<T>.take(n: Int): List<T>
fun <T> Iterable<T>.drop(n: Int): List<T>
fun <T> Iterable<T>.chunked(size: Int): List<List<T>>
fun <T> Iterable<T>.windowed(size: Int, step: Int = 1): List<List<T>>
fun <T> Iterable<T>.withIndex(): Iterable<IndexedValue<T>>
infix fun <T, R> Iterable<T>.zip(other: Iterable<R>): List<Pair<T, R>>
fun <T> Iterable<T>.joinToString(separator: CharSequence = ", ", prefix: CharSequence = "", postfix: CharSequence = "", transform: ((T) -> CharSequence)? = null): String
fun <K, V> Iterable<Pair<K, V>>.toMap(): Map<K, V>
fun Iterable<Int>.sum(): Int
data class IndexedValue<out T>(val index: Int, val value: T)

/** Creates a [Comparator] using the function to transform value to a [Comparable] instance for comparison. */
fun <T> compareBy(vararg selectors: (T) -> Comparable<*>?): Comparator<T>
fun interface Comparator<T> {
    fun compare(a: T, b: T): Int
}
/** Returns the greater of two values. */
fun <T : Comparable<T>> maxOf(a: T, b: T): T
/** Returns the smaller of two values. */
fun <T : Comparable<T>> minOf(a: T, b: T): T
