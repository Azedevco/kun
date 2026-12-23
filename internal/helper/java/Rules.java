import org.jetbrains.kotlin.cli.common.ExitCode;
import org.jetbrains.kotlin.cli.jvm.K2JVMCompiler;
import org.jetbrains.org.objectweb.asm.tree.MethodNode;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import java.util.stream.Stream;

/**
 * Tests the tokeniser and the rules of Literals with small sources; TestLiteralRules runs
 * it. Not a part of helper.jar. Every patch is compared with what the compiler makes.
 *
 * <pre>Rules STDLIB WORK</pre>
 */
final class Rules {
    private static int failed;
    private static String stdlib;
    private static Path work;

    public static void main(String[] a) throws Exception {
        stdlib = a[0];
        work = Path.of(a[1]);

        tokens("val a = \"x\" + 'c' + 12 + 0xFF + 3L + 1.5 + 2f + true", "S:x I:12 I:255 J:3 D:1.5 F:2.0 Z:true");
        tokens("val a = \"one ${b(\"two\", 3)} three $c four\\n\"", "S:one  S:two I:3 S: three  S: four\n");
        tokens("/* \"no\" /* 1 */ 2 */ val a = 5 // \"no\" 6", "I:5");
        tokens("val a = \"\"\"raw \"quoted\" \\n $\"\"\"", "S:raw \"quoted\" \\n $");
        tokens("val x1 = a2.b3(1_000, 0b11)", "I:1000 I:3");
        tokens("val r = 1..5", "I:1 I:5");
        tokens("val s = \"\\u00e9\\t\\$x\"", "S:\u00e9\t$x");
        refusedText("fun f() { val a = \"unfinished\n }", "unfinished");

        // kind: what is accepted
        ok("text", "fun f() = \"a\"", "fun f() = \"b\"");
        ok("text to empty and back", "fun f() = \"a\"", "fun f() = \"\"", "fun f() = \"a\"");
        ok("a template's parts", "fun f(x: Int) = \"count $x of all\"", "fun f(x: Int) = \"number $x of many\"");
        ok("numbers", "fun f(x: Any) {}\nfun g() { f(5); f(6L); f(1.5); f(2f) }", "fun f(x: Any) {}\nfun g() { f(70000); f(9L); f(2.5); f(7f) }");
        ok("small and large numbers", "fun f(x: Int) {}\nfun g() { f(5) }", "fun f(x: Int) {}\nfun g() { f(200) }", "fun f(x: Int) {}\nfun g() { f(1000000) }", "fun f(x: Int) {}\nfun g() { f(1) }");
        ok("accumulated", "fun f() = \"a\"\nfun g() = \"b\"", "fun f() = \"a1\"\nfun g() = \"b\"", "fun f() = \"a1\"\nfun g() = \"b1\"", "fun f() = \"a2\"\nfun g() = \"b1\"", "fun f() = \"a\"\nfun g() = \"b\"");
        ok("two values swapped on two lines", "fun f() = \"a\"\nfun g() = \"b\"", "fun f() = \"b\"\nfun g() = \"a\"", "fun f() = \"a\"\nfun g() = \"b\"");
        ok("only spaces", "fun f() = \"a\"", "fun f()  =   \"a\"");
        ok("a comment on the line", "fun f() = \"a\" // x 1", "fun f() = \"b\" // yy 2");
        ok("in a lambda", "fun f() = listOf(1).map { \"xx\" + it }", "fun f() = listOf(1).map { \"yyy\" + it }");
        ok("an argument with a default value of another function", "fun f(a: String, b: Int = 3) {}\nfun g() { f(\"x\") }", "fun f(a: String, b: Int = 3) {}\nfun g() { f(\"y\") }");

        no("more than a literal", "more than literals", "fun f() = \"a\"", "fun f() = \"a\" + 1");
        no("another line", "", "fun f() = \"a\"", "\nfun f() = \"b\"");
        no("const", "copied to where", "const val A = \"a\"\nfun f() = A", "const val A = \"b\"\nfun f() = A");
        no("an annotation", "", "@Deprecated(\"a\") fun f() {}", "@Deprecated(\"b\") fun f() {}");
        ok("the only branch of when", "fun f(x: String) = when (x) { \"a\" -> 1; else -> 2 }", "fun f(x: String) = when (x) { \"b\" -> 1; else -> 2 }");
        no("a branch of when", "when", "fun f(x: String) = when (x) { \"a\" -> 1; \"b\" -> 2; \"c\" -> 3; else -> 4 }", "fun f(x: String) = when (x) { \"a\" -> 1; \"d\" -> 2; \"c\" -> 3; else -> 4 }");
        ok("a condition", "fun f(x: Int) = if (x > 5) 1 else 2", "fun f(x: Int) = if (x > 6) 1 else 2");
        no("an inline function", "inline", "inline fun f() = \"a\"", "inline fun f() = \"b\"");
        no("evaluated by the compiler", "evaluate", "fun f() = 60 * 1000", "fun f() = 61 * 1000");
        no("the same value twice", "", "fun f(a: Int, b: Int) {}\nfun g(i: Int) { f(b = 5, a = 5) }", "fun f(a: Int, b: Int) {}\nfun g(i: Int) { f(b = 6, a = 5) }");
        no("a boolean variable", "decide a branch", "fun f(): Int { val a = true\n if (a) return 1\n return 2 }", "fun f(): Int { val a = false\n if (a) return 1\n return 2 }");
        no("a number that decides", "decide a branch", "fun f(): Int { val a = 3\n if (a > 2) return 1\n return 2 }", "fun f(): Int { val a = 1\n if (a > 2) return 1\n return 2 }");
        no("a var that starts with 0", "set twice", "fun g(x: () -> Unit) { x() }\nfun f(): Float { var a = 0f\n for (i in listOf(1)) a = 2f\n return a }", "fun g(x: () -> Unit) { x() }\nfun f(): Float { var a = 1f\n for (i in listOf(1)) a = 2f\n return a }");
        no("a value computed in steps", "computed once", "val x = listOf(\"a\").size\nval y = listOf(\"b\", \"c\")", "val x = listOf(\"a\").size\nval y = listOf(\"b\", \"d\")");
        ok("a value of the class, set through its field", "class A { companion object { val x = listOf(\"a\") } }", "class A { companion object { val x = listOf(\"b\") } }");
        ok("an int with a long", "fun f(x: Long) = x / 60", "fun f(x: Long) = x / 3600", "fun f(x: Long) = x / 7");
        no("an int with a long becomes 1", "converted", "fun f(x: Long) = x / 60", "fun f(x: Long) = x / 1");
        no("an int with a long was 1", "converted", "fun f(x: Long) = x / 1", "fun f(x: Long) = x / 60");
        no("a property that becomes 0", "default value", "class A { private var x = 4L\n fun f() = x++ }", "class A { private var x = 0L\n fun f() = x++ }");
        no("a property that becomes false", "default value", "class A { private var x = true\n fun f() { x = !x } }", "class A { private var x = false\n fun f() { x = !x } }");
        ok("a property", "class A { private var x = 4L\n fun f() = x++ }", "class A { private var x = 5L\n fun f() = x++ }");
        no("the same value on both sides of in", "several", "fun g(x: String) = listOf(x)\nfun f(x: String) = x + \"aa\" in g(\"aa\")", "fun g(x: String) = listOf(x)\nfun f(x: String) = x + \"aa\" in g(\"bb\")");

        // numbers that are not in the code, next to one that a compiler added
        String w = "fun f(t: Int): List<String> = when (t) {\n 0 -> listOf(\"z\")\n %s -> listOf(\"a\", \"b\")\n %s -> listOf(\"c\", \"d\")\n else -> listOf()\n}";
        no("the number of a branch, there is an index like it", "when", String.format(w, "1", "2"), String.format(w, "4", "2"));
        no("the number of a branch, there is a size like it", "when", String.format(w, "1", "2"), String.format(w, "1", "5"));
        no("the last of several numbers of a branch", "when", String.format(w, "1", "5, 2"), String.format(w, "1", "5, 7"));
        no("the first of several numbers of a branch", "when", String.format(w, "1", "2,\n 5"), String.format(w, "1", "3,\n 5"));
        ok("a text in a branch", String.format(w, "1", "2"), String.format(w, "1", "2").replace("\"b\"", "\"bb\""));
        no("+= and an array", "", "fun g(x: Any) {}\nfun f(n: Int) { var i = n\n i += 2; g(listOf(\"a\", \"b\"))\n g(i) }", "fun g(x: Any) {}\nfun f(n: Int) { var i = n\n i += 3; g(listOf(\"a\", \"b\"))\n g(i) }");
        no("-= and the same number", "", "fun g(x: Any) {}\nfun f(n: Int) { var i = n\n i -= 7; g(7)\n g(i) }", "fun g(x: Any) {}\nfun f(n: Int) { var i = n\n i -= 8; g(7)\n g(i) }");
        no("a number in a format's arguments", "", "fun f(n: Int) = \"%d\".format(1)", "fun f(n: Int) = \"%d\".format(2)");
        ok("a text in a vararg", "fun f() = listOf(\"a\", \"b\")", "fun f() = listOf(\"a\", \"c\")");
        no("a constant with a small name", "evaluate", "const val mask = 15\nfun g(x: Any) {}\nfun f() { g(10 % mask) }", "const val mask = 15\nfun g(x: Any) {}\nfun f() { g(100 % mask) }");
        no("a constant with a small name, qualified", "evaluate", "object A { const val mask = 15 }\nfun g(x: Any) {}\nfun f() { g(10 % A.mask) }", "object A { const val mask = 15 }\nfun g(x: Any) {}\nfun f() { g(100 % A.mask) }");
        no("a constant's member", "evaluate", "const val mask = 15\nfun g(x: Any) {}\nfun f() { g(mask.and(5)) }", "const val mask = 15\nfun g(x: Any) {}\nfun f() { g(mask.and(16)) }");
        ok("a variable with a small name", "fun g(x: Any) {}\nfun f(mask: Int) { g(10 % mask) }", "fun g(x: Any) {}\nfun f(mask: Int) { g(100 % mask) }");

        target = "17"; // templates are one instruction now
        String t = "fun f(x: String?, y: Any): String { return ";
        ok("a template", t + "\"aa ${x} bb $y cc\"\n }", t + "\"dd ${x} bb $y e\"\n }", t + "\"aa ${x} b $y cc\"\n }");
        ok("equal parts of a template", t + "\"aa${x}aa${y}aa\"\n }", t + "\"aa${x}bb${y}aa\"\n }", t + "\"bb${x}aa${y}aa\"\n }", t + "\"aa${x}aa${y}bb\"\n }");
        ok("equal texts in a template", t + "\"-${x ?: \"aa\"}+${if (y == x) \"aa\" else \"aa\"}\"\n }", t + "\"-${x ?: \"aa\"}+${if (y == x) \"bb\" else \"aa\"}\"\n }", t + "\"-${x ?: \"bb\"}+${if (y == x) \"aa\" else \"aa\"}\"\n }");
        no("a part and a text in it are equal", "several", t + "\"aa${x ?: \"aa\"}\"\n }", t + "\"aa${x ?: \"bb\"}\"\n }");
        no("a part and a text in it are equal, the other one", "several", t + "\"aa${x ?: \"aa\"}\"\n }", t + "\"bb${x ?: \"aa\"}\"\n }");
        ok("a part and a text in it, both", t + "\"aa${x ?: \"aa\"}\"\n }", t + "\"bb${x ?: \"bb\"}\"\n }");
        no("a template in a template", "several", t + "\"aa${x ?: \"aa$y\"}\"\n }", t + "\"aa${x ?: \"bb$y\"}\"\n }");

        // functions that are called by composables: is running these again enough?
        shows("in a composable", true, "fun a() = \"x\"\nfun Screen(c: Composer) { println(a()) }");
        shows("through another function", true, "fun a() = \"x\"\nfun b() = a() + a()\nfun Screen(c: Composer) { println(b()) }");
        shows("remembered", false, "fun a() = \"x\"\nfun Screen(c: Composer) { var v = c.rememberedValue()\n if (v == null) { v = a()\n c.updateRememberedValue(v) }\n println(v) }");
        shows("after something remembered", true, "fun a() = \"x\"\nfun Screen(c: Composer) { c.updateRememberedValue(1)\n println(a()) }");
        shows("in a method", false, "fun a() = \"x\"\nclass Model { val v = a() }\nfun Screen(c: Composer) { println(a()) }");
        shows("in a lambda", false, "fun a() = \"x\"\nfun Screen(c: Composer) { listOf(1).forEach { println(it) }\n run2 { a() } }\nfun run2(f: () -> String) {}");
        shows("a reference", false, "fun a() = \"x\"\nfun Screen(c: Composer) { run2(::a) }\nfun run2(f: () -> String) {}");
        shows("nobody", false, "fun a() = \"x\"");
        System.out.println(failed == 0 ? "RULES OK" : "RULES " + failed + " failed");
    }

    private static void fail(String name, String text) {
        failed++;
        System.out.println(name + ": " + text);
    }

    private static void tokens(String text, String want) {
        String got;
        try {
            got = new Literals.Source(text).toks.stream().map(t -> t.kind + ":" + t.val).collect(Collectors.joining(" "));
        } catch (Literals.Refused e) {
            got = "refused: " + e.getMessage();
        }
        if (!got.equals(want)) fail(text, "[" + got + "], want [" + want + "]");
    }

    private static void refusedText(String text, String why) {
        try {
            new Literals.Source(text);
            fail(text, "accepted");
        } catch (Literals.Refused e) {
            if (!e.getMessage().contains(why)) fail(text, e.getMessage());
        }
    }

    /** Each version is patched into the result of the one before. */
    private static void ok(String name, String... versions) throws Exception {
        Map<String, byte[]> now = compile(versions[0]);
        for (int i = 1; i < versions.length; i++) {
            List<Literals.Cls> l = classes(now);
            try {
                for (Literals.Cls c : Literals.patch(l, versions[i - 1], versions[i], n -> null).classes) now.put(c.name, c.bytes());
            } catch (Literals.Refused e) {
                fail(name, "refused: " + e.getMessage());
                return;
            }
            compare(name + ", version " + i, now, compile(versions[i]));
        }
    }

    private static void no(String name, String why, String before, String after) throws Exception {
        Map<String, byte[]> now = compile(before);
        try {
            Literals.patch(classes(now), before, after, n -> null);
            fail(name, "accepted");
        } catch (Literals.Refused e) {
            if (!e.getMessage().contains(why)) fail(name, "refused because of: " + e.getMessage());
        }
    }

    private static void shows(String name, boolean want, String text) throws Exception {
        List<Literals.Cls> l = classes(compile("package androidx.compose.runtime\ninterface Composer { fun rememberedValue(): Any?\n fun updateRememberedValue(v: Any?) }\n" + text));
        Set<MethodNode> a = Collections.newSetFromMap(new IdentityHashMap<>());
        for (Literals.Cls c : l) for (MethodNode m : c.node.methods) if (m.name.equals("a") && m.desc.startsWith("()")) a.add(m);
        if (a.size() != 1 || Literals.called(l, a) != want) fail(name, a.size() + " functions, want " + want);
    }

    private static void compare(String name, Map<String, byte[]> mine, Map<String, byte[]> real) throws Exception {
        if (!mine.keySet().equals(real.keySet())) fail(name, "other classes");
        for (String n : mine.keySet()) {
            Literals.Diff d = Literals.merge(new Literals.Cls(n, mine.get(n)), new Literals.Cls(n, real.get(n)));
            if (!d.same()) fail(name, n + " is not what the compiler makes: " + d.shape + " " + d.names);
        }
    }

    private static List<Literals.Cls> classes(Map<String, byte[]> m) {
        List<Literals.Cls> l = new ArrayList<>();
        m.forEach((n, b) -> l.add(new Literals.Cls(n, b)));
        return l;
    }

    private static int count;
    private static String target = "1.8";

    private static Map<String, byte[]> compile(String text) throws Exception {
        Path dir = work.resolve("" + count++), src = Files.createDirectories(dir).resolve("A.kt"), out = dir.resolve("out");
        Files.writeString(src, text);
        ExitCode code = new K2JVMCompiler().exec(System.out, "-no-stdlib", "-no-reflect", "-nowarn", "-jvm-target", target, "-cp", stdlib, "-d", out.toString(), src.toString());
        if (code != ExitCode.OK) throw new Exception("does not compile: " + text);
        Map<String, byte[]> m = new HashMap<>();
        try (Stream<Path> s = Files.walk(out)) {
            for (Path p : (Iterable<Path>) s.filter(x -> x.toString().endsWith(".class"))::iterator) m.put(out.relativize(p).toString().replace(".class", ""), Files.readAllBytes(p));
        }
        return m;
    }
}
