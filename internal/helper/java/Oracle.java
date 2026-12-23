import org.jetbrains.kotlin.cli.common.ExitCode;
import org.jetbrains.kotlin.cli.jvm.K2JVMCompiler;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Random;
import java.util.Set;
import java.util.TreeMap;
import java.util.stream.Collectors;
import java.util.stream.Stream;

/**
 * Compares literal patches with the real compiler on a whole module; TestLiteralOracle runs it.
 * Not a part of helper.jar.
 *
 * <p>Each round changes many literals of all files at random, patches the classes, compiles
 * the changed sources, and compares every class of the module. Rounds build on each other:
 * the patched classes are patched again, as in a session.
 *
 * <pre>Oracle ARGS_FILE CLASSES WORK ROUNDS SEED</pre>
 * ARGS_FILE has the compiler arguments one per line, sources included.
 */
final class Oracle {
    private static Random random;
    private static final Map<Character, int[]> KINDS = new TreeMap<>(); // tried, accepted
    private static final Map<String, Integer> WHY = new HashMap<>();
    private static final boolean SHOW = Boolean.getBoolean("show");

    static final class File {
        Path path;
        String original, text, next, last;
        final Map<String, byte[]> classes = new TreeMap<>();
        final Map<String, byte[]> before = new TreeMap<>(); // the round
        Set<String> touched = new HashSet<>();
    }

    public static void main(String[] a) throws Exception {
        List<String> args = Files.readAllLines(Path.of(a[0]));
        Path root = Path.of(a[1]), work = Path.of(a[2]);
        int rounds = Integer.parseInt(a[3]);
        random = new Random(Long.parseLong(a[4]));
        List<File> files = new ArrayList<>();
        Map<String, File> bySource = new HashMap<>();
        for (String s : args) {
            if (!s.endsWith(".kt") || s.startsWith("-")) continue;
            File f = new File();
            f.path = Path.of(s);
            f.text = f.original = Files.readString(f.path);
            files.add(f);
            bySource.merge(pkg(f.text) + f.path.getFileName(), f, (x, y) -> new File());
        }
        // the reference is compiled here as well: Gradle's may be older than the sources
        Path base = work.resolve("base");
        if (!compile(args, base, List.of())) throw new Exception("the module does not compile");
        Map<String, byte[]> all = read(base);
        int stray = 0;
        for (Map.Entry<String, byte[]> e : all.entrySet()) {
            Literals.Cls c = new Literals.Cls(e.getKey(), e.getValue());
            int i = e.getKey().lastIndexOf('/');
            File f = bySource.get(e.getKey().substring(0, i + 1) + c.node.sourceFile);
            if (f == null || f.path == null) stray++;
            else f.classes.put(e.getKey(), e.getValue());
        }
        System.out.println(files.size() + " files, " + all.size() + " classes (" + stray + " without a source file)");
        int wrong = 0, compared = 0, patched = 0, edits = 0, direct = 0, grouped = 0, full = 0;
        long nanos = 0;
        try {
            for (int r = 0; r < rounds; r++) {
                for (File f : files) {
                    f.touched.clear();
                    f.before.clear();
                    f.before.putAll(f.classes);
                    f.next = null;
                    String to = mutate(f, r);
                    if (to == null) continue;
                    long t = System.nanoTime();
                    List<Literals.Cls> cs = parse(f);
                    Literals.Patch p;
                    try {
                        p = Literals.patch(cs, f.text, to, n -> null);
                    } catch (Literals.Refused e) {
                        count("together: " + e.getMessage().replaceAll("^line \\d+, .*?: ", ""));
                        continue;
                    }
                    Set<Integer> keys = Literals.groups(cs, p.methods);
                    if (p.direct) direct++;
                    else if (keys != null) grouped++;
                    else full++;
                    for (Literals.Cls c : p.classes) {
                        f.classes.put(c.name, c.bytes());
                        f.touched.add(c.name);
                    }
                    nanos += System.nanoTime() - t;
                    f.next = to;
                    Files.writeString(f.path, to);
                }
                Path out = work.resolve("round");
                if (!compile(args, out, files)) {
                    System.out.println("round " + r + ": does not compile, rounds end here");
                    wrong++;
                    break;
                }
                Map<String, byte[]> real = read(out);
                Map<String, byte[]> mine = new TreeMap<>(all);
                Set<String> touched = new HashSet<>();
                for (File f : files) {
                    mine.putAll(f.classes);
                    touched.addAll(f.touched);
                    if (f.next != null) {
                        edits += diff(f.text, f.next);
                        f.last = f.text;
                        f.text = f.next;
                    }
                }
                patched += touched.size();
                if (!mine.keySet().equals(real.keySet())) {
                    wrong++;
                    System.out.println("round " + r + ": other classes " + real.size() + " instead of " + mine.size());
                }
                for (String n : mine.keySet()) {
                    if (real.get(n) == null) continue;
                    compared++;
                    Literals.Diff d = Literals.merge(new Literals.Cls(n, mine.get(n)), new Literals.Cls(n, real.get(n)));
                    if (!d.same()) {
                        wrong++;
                        String keep = System.getProperty("keep", "");
                        if (!keep.isEmpty()) {
                            Path k = Files.createDirectories(Path.of(keep, r + n.replace('/', '.')));
                            Files.write(k.resolve("patched.class"), mine.get(n));
                            Files.write(k.resolve("compiled.class"), real.get(n));
                            for (File f : files) {
                                if (!f.classes.containsKey(n)) continue;
                                Files.write(k.resolve("before.class"), f.before.get(n));
                                Files.writeString(k.resolve("before.kt"), f.last == null ? f.text : f.last);
                                Files.writeString(k.resolve("after.kt"), f.text);
                            }
                        }
                        System.out.println("WRONG round " + r + " " + n + ": " + d.shape + " " + d.names + (touched.contains(n) ? "" : " (not patched)"));
                    }
                }
                System.out.println("round " + r + ": " + touched.size() + " classes patched");
            }
        } finally {
            for (File f : files) Files.writeString(f.path, f.original);
        }
        KINDS.forEach((k, v) -> System.out.println("  kind " + k + ": " + v[1] + " of " + v[0] + " accepted"));
        WHY.entrySet().stream().sorted((x, y) -> y.getValue() - x.getValue()).limit(25).forEach(e -> System.out.println("  " + e.getValue() + " x " + e.getKey()));
        System.out.println("edits " + edits + ", files direct " + direct + ", by group " + grouped + ", everything " + full + ", patch time per file "
                + nanos / 1000 / Math.max(1, direct + grouped + full) + " us");
        System.out.println("RESULT classes compared " + compared + ", patched " + patched + ", wrong " + wrong);
    }

    private static List<Literals.Cls> parse(File f) {
        return f.classes.entrySet().stream().map(e -> new Literals.Cls(e.getKey(), e.getValue())).collect(Collectors.toList());
    }

    private static int diff(String a, String b) throws Exception {
        Literals.Source x = new Literals.Source(a), y = new Literals.Source(b);
        int n = 0;
        for (int i = 0; i < x.toks.size(); i++) if (!x.toks.get(i).val.equals(y.toks.get(i).val)) n++;
        return n;
    }

    private static void count(String why) {
        WHY.merge(why, 1, Integer::sum);
    }

    /** The text with every literal changed that is accepted alone, or some of them. */
    private static String mutate(File f, int round) {
        Literals.Source s;
        try {
            s = new Literals.Source(f.text);
        } catch (Literals.Refused e) {
            count("file: " + e.getMessage());
            return null;
        }
        List<String[]> ok = new ArrayList<>(); // start, end, text
        for (Literals.Tok t : s.toks) {
            String to = other(f, t);
            if (to == null) continue;
            int[] k = KINDS.computeIfAbsent(t.kind, x -> new int[2]);
            k[0]++;
            String text = f.text.substring(0, t.start) + to + f.text.substring(t.end);
            try {
                Literals.patch(parse(f), f.text, text, n -> null);
            } catch (Literals.Refused e) {
                String why = e.getMessage().replaceAll("^line \\d+, .*?: ", "");
                count(why);
                if (SHOW) System.out.println("refused " + f.path.getFileName() + " " + e.getMessage());
                continue;
            }
            k[1]++;
            if (round % 3 == 0 || random.nextInt(3) > 0) ok.add(new String[] {"" + t.start, "" + t.end, to});
        }
        if (ok.isEmpty()) return null;
        StringBuilder b = new StringBuilder();
        int last = 0;
        for (String[] e : ok) {
            b.append(f.text, last, Integer.parseInt(e[0])).append(e[2]);
            last = Integer.parseInt(e[1]);
        }
        return b.append(f.text.substring(last)).toString();
    }

    private static final String[] STRINGS = {"x", "ab", "Zq", "two words", "\\n", "\\u00e9", "a\\$b", "q\\\"q", "ə日本", "😀", "longer text with 5 numbers 1.0", "-"};
    private static final int[] INTS = {1, 2, 3, 4, 5, 6, 7, 14, 48, 100, 127, 128, 255, 384, 1000, 32767, 32768, 70000, 99999999, Integer.MAX_VALUE};

    private static String other(File f, Literals.Tok t) {
        String old = f.text.substring(t.start, t.end);
        switch (t.kind) {
            case 'S': {
                boolean raw = f.text.startsWith("\"\"\"", t.start - 3) || old.contains("\n") || t.piece && inRaw(f.text, t.start);
                String x = STRINGS[random.nextInt(STRINGS.length)];
                if (raw) x = x.contains("\\") ? "raw" : x;
                switch (random.nextInt(5)) {
                    case 0: return x;
                    case 1: return x + old;
                    case 2: return "";
                    case 3: return old.equals("a") ? "b" : "a";
                    default: return old + x;
                }
            }
            case 'Z':
                return old.equals("true") ? "false" : "true";
            case 'I': {
                int v = INTS[random.nextInt(INTS.length)];
                if (random.nextInt(6) == 0) v = 0;
                if (random.nextInt(3) == 0) v = (int) Math.min(Integer.MAX_VALUE, (Long) t.val + 1);
                return random.nextInt(8) == 0 ? "0x" + Integer.toHexString(v) : "" + v;
            }
            case 'J':
                return random.nextBoolean() ? "0xFF" + String.format("%06X", random.nextInt(1 << 24)) : (long) INTS[random.nextInt(INTS.length)] * (random.nextInt(9) == 0 ? 0 : 1) + "L";
            case 'F':
                return new String[] {"0f", "1f", "2.0f", "0.5f", ((Float) t.val + 7.25f) + "f", "1e3f"}[random.nextInt(6)];
            default:
                return new String[] {"0.0", "1.0", "2.5", "" + ((Double) t.val + 0.125)}[random.nextInt(4)];
        }
    }

    private static boolean inRaw(String s, int at) {
        int line = s.lastIndexOf('\n', at);
        return s.substring(line + 1, at).contains("\"\"\"") || (s.substring(0, at).split("\"\"\"", -1).length & 1) == 0;
    }

    private static String pkg(String text) {
        java.util.regex.Matcher m = java.util.regex.Pattern.compile("(?m)^\\s*package\\s+([\\w.`]+)").matcher(text);
        return m.find() ? m.group(1).replace("`", "").replace('.', '/') + "/" : "";
    }

    private static Map<String, byte[]> read(Path dir) throws IOException {
        Map<String, byte[]> out = new TreeMap<>();
        try (Stream<Path> s = Files.walk(dir)) {
            for (Path p : (Iterable<Path>) s.filter(x -> x.toString().endsWith(".class"))::iterator) out.put(dir.relativize(p).toString(), Files.readAllBytes(p));
        }
        return out;
    }

    private static boolean compile(List<String> args, Path out, List<File> changed) throws Exception {
        if (Files.exists(out)) {
            try (Stream<Path> s = Files.walk(out)) {
                for (Path p : (Iterable<Path>) s.sorted(java.util.Comparator.reverseOrder())::iterator) Files.delete(p);
            }
        }
        Files.createDirectories(out);
        List<String> l = new ArrayList<>(args);
        l.set(l.indexOf("-d") + 1, out.toString());
        java.io.ByteArrayOutputStream text = new java.io.ByteArrayOutputStream();
        ExitCode code;
        try (java.io.PrintStream p = new java.io.PrintStream(text, true, StandardCharsets.UTF_8)) {
            code = new K2JVMCompiler().exec(p, l.toArray(new String[0]));
        }
        if (code != ExitCode.OK) {
            text.toString(StandardCharsets.UTF_8).lines().filter(x -> x.contains("error:")).limit(10).forEach(System.out::println);
        }
        return code == ExitCode.OK;
    }
}
