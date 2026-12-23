import com.android.tools.r8.AssertionsConfiguration;
import com.android.tools.r8.ArchiveClassFileProvider;
import com.android.tools.r8.ByteDataView;
import com.android.tools.r8.ClassFileResourceProvider;
import com.android.tools.r8.CompilationMode;
import com.android.tools.r8.D8;
import com.android.tools.r8.D8Command;
import com.android.tools.r8.DexFilePerClassFileConsumer;
import com.android.tools.r8.DexIndexedConsumer;
import com.android.tools.r8.Diagnostic;
import com.android.tools.r8.DiagnosticsHandler;
import com.android.tools.r8.DirectoryClassFileProvider;
import com.android.tools.r8.origin.Origin;

import org.jetbrains.kotlin.cli.common.ExitCode;
import org.jetbrains.kotlin.cli.common.messages.MessageRenderer;
import org.jetbrains.kotlin.cli.jvm.K2JVMCompiler;
import org.jetbrains.org.objectweb.asm.tree.MethodInsnNode;
import org.jetbrains.org.objectweb.asm.tree.MethodNode;

import java.io.BufferedInputStream;
import java.io.BufferedOutputStream;
import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.Optional;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;

/**
 * Keeps the project's own Kotlin compiler and AGP's own D8 warm in one JVM. It knows
 * nothing about projects: kun sends complete argument lists.
 *
 * <p>Both directions carry messages of the same form: int32 number, int32 count, then count
 * times int32 length + bytes. The first field of a request is the operation, of a reply "ok"
 * or "error"; a reply has the number of its request. Requests run side by side, only
 * compilations wait for each other: a literal edit does not wait for a compiler that works
 * in the background. The end of stdin (kun is gone, however it died) ends the process,
 * and so does being idle for too long.
 *
 * <p>Rebuild helper.jar with build.sh after a change here.
 */
public final class KunHelper {
    private static volatile long lastUse = System.nanoTime();
    private static final AtomicInteger busy = new AtomicInteger();
    private static volatile boolean dirty; // there is garbage

    public static void main(String[] args) throws Exception {
        long idleMillis = Long.parseLong(args[0]);
        // the environment (and with it the opened classpath jars) survives a compilation;
        // this is what the Kotlin daemon does as well
        System.setProperty("kotlin.environment.keepalive", "true");
        System.setProperty("idea.io.use.nio2", "true");
        System.setProperty("java.awt.headless", "true");
        DataInputStream in = new DataInputStream(new BufferedInputStream(System.in, 1 << 16));
        DataOutputStream out = new DataOutputStream(new BufferedOutputStream(System.out, 1 << 16));
        System.setOut(System.err); // nothing but messages may reach the pipe

        Thread idle = new Thread(() -> {
            try {
                while (true) {
                    long quiet = (System.nanoTime() - lastUse) / 1_000_000L;
                    boolean free = busy.get() == 0;
                    if (free && quiet >= idleMillis) Runtime.getRuntime().halt(0);
                    if (free && dirty && quiet >= 150) {
                        // One compilation allocates about as much as the young generation
                        // holds. Starting each one with an empty heap means that nobody
                        // waits for a collection in the middle of it.
                        dirty = false;
                        System.gc();
                    }
                    Thread.sleep(dirty ? 50 : 500);
                }
            } catch (InterruptedException e) {
                // ends with the process
            }
        }, "idle");
        idle.setDaemon(true);
        idle.start();

        ExecutorService requests = Executors.newCachedThreadPool(r -> new Thread(null, r, "request", 16 << 20));
        while (true) {
            int number;
            List<byte[]> req;
            try {
                number = in.readInt();
                req = read(in);
            } catch (EOFException e) {
                Runtime.getRuntime().halt(0);
                return;
            }
            busy.incrementAndGet();
            requests.execute(() -> {
                List<byte[]> reply = serve(new Fields(req));
                try {
                    synchronized (out) {
                        out.writeInt(number);
                        out.writeInt(reply.size());
                        for (byte[] b : reply) {
                            out.writeInt(b.length);
                            out.write(b);
                        }
                        out.flush();
                    }
                } catch (IOException e) {
                    Runtime.getRuntime().halt(0); // nobody listens
                }
                lastUse = System.nanoTime();
                busy.decrementAndGet();
            });
        }
    }

    private static List<byte[]> serve(Fields req) {
        List<byte[]> reply = new ArrayList<>();
        try {
            reply.add(utf8("ok"));
            handle(req.text(), req, reply);
        } catch (Throwable t) { // also StackOverflowError and OutOfMemoryError: the caller falls back
            reply.clear();
            reply.add(utf8("error"));
            StringWriter w = new StringWriter();
            t.printStackTrace(new PrintWriter(w));
            reply.add(utf8(w.toString()));
        }
        return reply;
    }

    private static List<byte[]> read(DataInputStream in) throws IOException {
        int n = in.readInt();
        List<byte[]> l = new ArrayList<>(n);
        for (int i = 0; i < n; i++) l.add(in.readNBytes(in.readInt()));
        return l;
    }

    /** The fields of a request, taken one after the other. */
    private static final class Fields {
        private final List<byte[]> all;
        private int at;

        Fields(List<byte[]> all) {
            this.all = all;
        }

        byte[] bytes() {
            return all.get(at++);
        }

        String text() {
            return new String(bytes(), StandardCharsets.UTF_8);
        }

        int number() {
            return Integer.parseInt(text());
        }

        /** A count and as many texts. */
        List<String> list() {
            List<String> l = new ArrayList<>();
            for (int n = number(); n > 0; n--) l.add(text());
            return l;
        }

        List<String> rest() {
            List<String> l = new ArrayList<>();
            while (at < all.size()) l.add(text());
            return l;
        }

        /** A count and as many names with contents. */
        List<Literals.Cls> classes() {
            List<Literals.Cls> l = new ArrayList<>();
            for (int n = number(); n > 0; n--) l.add(new Literals.Cls(text(), bytes()));
            return l;
        }
    }

    private static byte[] utf8(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    private static final boolean TIMES = System.getenv("KUN_TIMES") != null;
    private static final Object COMPILER = new Object();

    private static void handle(String op, Fields a, List<byte[]> reply) throws Exception {
        switch (op) {
            case "ping":
                return;
            case "compile": {
                // GRADLE_STYLE is what the Gradle plugin prints: one parser serves both
                ByteArrayOutputStream text = new ByteArrayOutputStream();
                ExitCode code;
                synchronized (COMPILER) {
                    try (PrintStream p = new PrintStream(text, true, StandardCharsets.UTF_8)) {
                        code = new K2JVMCompiler().exec(p, MessageRenderer.GRADLE_STYLE, a.rest().toArray(new String[0]));
                    }
                }
                dirty = true;
                reply.add(utf8(code.name()));
                reply.add(text.toByteArray());
                return;
            }
            case "dex": {
                Options o = new Options(a);
                Collector archives = new Collector(true), classes = new Collector(false);
                List<byte[]> files = new ArrayList<>();
                for (String f : a.rest()) files.add(Files.readAllBytes(Path.of(f)));
                dex(o, files, archives, classes);
                archives.addTo(reply);
                classes.addTo(reply);
                return;
            }
            case "split": {
                int minApi = a.number();
                Collector classes = new Collector(false);
                List<byte[]> files = new ArrayList<>();
                for (String f : a.rest()) files.add(Files.readAllBytes(Path.of(f)));
                split(minApi, files, classes);
                classes.addTo(reply);
                return;
            }
            case "literal":
                literal(a, reply);
                return;
            case "merge":
                merge(a, reply);
                return;
            case "warm":
                warm(a);
                return;
            default:
                throw new IllegalArgumentException(op);
        }
    }

    // ---- literal edits -----------------------------------------------------------------

    // jars never change: kun gives copies of those that a build can rewrite
    private static final Map<String, Optional<ZipFile>> JARS = new ConcurrentHashMap<>();
    private static final Map<String, byte[]> FOUND = new ConcurrentHashMap<>();

    /** The class files that calls are looked up in: directories and jars. */
    private static Literals.Lookup lookup(List<String> path, Map<String, byte[]> own) {
        return name -> {
            try {
                if (own.containsKey(name)) return own.get(name);
                for (String d : path) {
                    if (d.endsWith(".jar")) continue;
                    Path p = Path.of(d, name + ".class");
                    if (Files.exists(p)) return Files.readAllBytes(p);
                }
                for (String j : path) {
                    if (!j.endsWith(".jar")) continue;
                    Optional<ZipFile> zip = JARS.computeIfAbsent(j, f -> {
                        try {
                            return Optional.of(new ZipFile(f));
                        } catch (IOException e) {
                            return Optional.empty();
                        }
                    });
                    ZipEntry e = zip.isPresent() ? zip.get().getEntry(name + ".class") : null;
                    if (e == null) continue;
                    byte[] b = FOUND.get(j + name);
                    if (b == null) {
                        try (InputStream in = zip.get().getInputStream(e)) {
                            b = in.readAllBytes();
                        }
                        FOUND.put(j + name, b);
                    }
                    return b;
                }
            } catch (IOException e) {
                // not found
            }
            return null;
        };
    }

    /**
     * Options, directories and jars, names of constants, "complete" if the last list has all
     * direct and indirect users, files (old text, new text, classes), other classes that use these.
     * The reply: "refused" and why, or "direct" / "groups" / "all" (how to show it), the group
     * keys, the changed methods and those that read the static fields, these fields, and the changed classes as class files and dex.
     */
    private static void literal(Fields a, List<byte[]> reply) throws Exception {
        long t0 = System.nanoTime();
        Options o = new Options(a);
        Map<String, byte[]> own = new HashMap<>(); // a compiler may be replacing their files
        Literals.Lookup lookup = lookup(a.list(), own);
        Set<String> consts = Set.copyOf(a.list());
        boolean complete = a.text().equals("complete");
        List<Literals.Cls> all = new ArrayList<>(), changed = new ArrayList<>();
        Set<MethodNode> called = Collections.newSetFromMap(new IdentityHashMap<>());
        Set<MethodNode> methods = Collections.newSetFromMap(new IdentityHashMap<>());
        List<Literals.Static> statics = new ArrayList<>();
        Set<Integer> keys = new TreeSet<>();
        boolean direct = true;
        List<String> names = new ArrayList<>();
        try {
            for (int n = a.number(); n > 0; n--) {
                String before = a.text(), after = a.text();
                List<Literals.Cls> classes = a.classes();
                for (Literals.Cls c : classes) own.put(c.name, c.data);
                Literals.Patch p = Literals.patch(classes, before, after, lookup, consts);
                all.addAll(classes);
                changed.addAll(p.classes);
                methods.addAll(p.methods);
                statics.addAll(p.statics);
                keys.addAll(p.callees);
                called.addAll(p.called);
                direct &= p.direct;
            }
            if (!direct || !called.isEmpty() || !statics.isEmpty()) all.addAll(a.classes());
            for (Literals.Static x : statics) { // also refuses if other classes have used it already
                Set<MethodNode> readers = Literals.readers(all, x);
                direct = direct && complete && Literals.read(all, x, lookup, keys);
                methods.addAll(readers);
            }
            for (Literals.Cls c : all) {
                for (MethodNode m : c.node.methods) if (methods.contains(m)) names.add("L" + c.node.name + ";->" + m.name + m.desc);
            }
            direct = direct && (called.isEmpty() || complete && Literals.called(all, called));
            if (!direct) {
                methods.removeIf(m -> m.name.equals("<clinit>"));
                keys = complete ? Literals.groups(all, methods) : null;
            }
        } catch (Literals.Refused e) {
            reply.add(utf8("refused"));
            reply.add(utf8(e.getMessage()));
            return;
        }
        show(direct, keys, reply);
        reply.add(utf8("" + names.size()));
        for (String n : names) reply.add(utf8(n));
        reply.add(utf8("" + statics.size()));
        for (Literals.Static x : statics) {
            reply.add(utf8(x.owner));
            reply.add(utf8(x.field));
            reply.add(utf8(x.desc));
            reply.add(utf8("" + x.kind));
            reply.add(utf8(x.value.toString()));
            reply.add(utf8("" + x.calls.size()));
            for (MethodInsnNode c : x.calls) {
                reply.add(utf8(c.owner));
                reply.add(utf8(c.name));
                reply.add(utf8(c.desc));
            }
        }
        List<byte[]> files = new ArrayList<>();
        for (Literals.Cls c : changed) files.add(c.bytes());
        long t1 = System.nanoTime();
        Collector dex = quickDex(o, files);
        if (TIMES) System.err.println("literal: patch " + (t1 - t0) / 1000 + " us, dex " + (System.nanoTime() - t1) / 1000 + " us");
        reply.add(utf8("" + changed.size()));
        for (int i = 0; i < files.size(); i++) {
            reply.add(utf8(changed.get(i).name));
            reply.add(files.get(i));
            reply.add(dex.out.get("L" + changed.get(i).node.name + ";"));
        }
    }

    /** Runs literal edits for a while and throws the results away: options, directories, a file. */
    private static void warm(Fields a) throws Exception {
        Options o = new Options(a);
        Map<String, byte[]> own = new HashMap<>();
        Literals.Lookup lookup = lookup(a.list(), own);
        String text = a.text();
        List<String> names = new ArrayList<>();
        List<byte[]> data = new ArrayList<>();
        for (int n = a.number(); n > 0; n--) {
            names.add(a.text());
            data.add(a.bytes());
            own.put(names.get(names.size() - 1), data.get(data.size() - 1));
        }
        long end = System.nanoTime() + 300_000_000L;
        List<String> variants = Literals.variants(text);
        for (int n = 0; n < 20 && !variants.isEmpty() && System.nanoTime() < end; n++) {
            String after = variants.get((int) ((System.nanoTime() >>> 10) % variants.size()));
            List<Literals.Cls> classes = new ArrayList<>();
            for (int i = 0; i < names.size(); i++) classes.add(new Literals.Cls(names.get(i), data.get(i)));
            try {
                Literals.Patch p = Literals.patch(classes, text, after, lookup);
                Literals.groups(classes, p.methods);
                List<byte[]> files = new ArrayList<>();
                for (Literals.Cls c : p.classes) files.add(c.bytes());
                quickDex(o, files);
            } catch (Literals.Refused e) {
                // not this one
            }
        }
        dirty = true;
    }

    private static void show(boolean direct, Set<Integer> keys, List<byte[]> reply) {
        reply.add(utf8(direct ? "direct" : keys != null ? "groups" : "all"));
        reply.add(utf8("" + (keys == null ? 0 : keys.size())));
        if (keys != null) for (int k : keys) reply.add(utf8("" + k));
    }

    /**
     * Options, compiled classes (name, the running version, the compiled one), all other
     * classes that may use these. The reply is how to show the difference, then for each
     * class "same", "code" or "shape", the changed methods, a class file that
     * continues the running one, and its dex unless it is the same on the same lines.
     */
    private static void merge(Fields a, List<byte[]> reply) throws Exception {
        Options o = new Options(a);
        List<Literals.Cls> live = new ArrayList<>(), real = new ArrayList<>();
        List<Literals.Diff> diffs = new ArrayList<>();
        Set<MethodNode> methods = Collections.newSetFromMap(new IdentityHashMap<>());
        boolean unknown = false;
        for (int n = a.number(); n > 0; n--) {
            String name = a.text();
            Literals.Cls x = new Literals.Cls(name, a.bytes()), y = new Literals.Cls(name, a.bytes());
            Literals.Diff d;
            try {
                d = Literals.merge(x, y);
            } catch (Literals.Refused e) {
                d = new Literals.Diff();
                d.shape = e.getMessage();
            }
            live.add(x);
            real.add(y);
            diffs.add(d);
            methods.addAll(d.methods);
            unknown |= d.shape != null;
        }
        methods.removeIf(m -> m.name.equals("<clinit>"));
        List<Literals.Cls> all = new ArrayList<>(live);
        all.addAll(a.classes());
        show(false, unknown ? null : Literals.groups(all, methods), reply);
        List<byte[]> files = new ArrayList<>(), changed = new ArrayList<>();
        for (int i = 0; i < real.size(); i++) {
            files.add(real.get(i).bytes());
            if (!diffs.get(i).same() || diffs.get(i).lines) changed.add(files.get(i));
        }
        Collector dex = quickDex(o, changed);
        reply.add(utf8("" + real.size()));
        for (int i = 0; i < real.size(); i++) {
            Literals.Diff d = diffs.get(i);
            reply.add(utf8(real.get(i).name));
            reply.add(utf8(d.same() ? "same" : d.initializer ? "initializer" : "code"));
            reply.add(utf8(String.join("\n", d.names)));
            reply.add(files.get(i));
            reply.add(d.same() && !d.lines ? new byte[0] : dex.out.get("L" + real.get(i).node.name + ";"));
        }
    }

    // ---- D8 ----------------------------------------------------------------------------

    private static final ExecutorService POOL = Executors.newFixedThreadPool(
            Math.max(1, Math.min(4, Runtime.getRuntime().availableProcessors() - 1)), r -> {
                Thread t = new Thread(r, "d8");
                t.setDaemon(true);
                return t;
            });

    /** What went wrong, as text; warnings are Gradle's business. */
    private static final class Diagnostics implements DiagnosticsHandler {
        final StringBuilder errors = new StringBuilder();

        @Override public synchronized void error(Diagnostic d) {
            errors.append(d.getDiagnosticMessage()).append('\n');
        }

        @Override public void warning(Diagnostic d) {}

        @Override public void info(Diagnostic d) {}
    }

    private static final class Collector implements DexFilePerClassFileConsumer {
        final Map<String, byte[]> out = new TreeMap<>();
        final boolean combine;
        boolean single = true; // no file has more than one class

        Collector(boolean combine) {
            this.combine = combine;
        }

        @Override public synchronized void accept(String primary, ByteDataView data, Set<String> all, DiagnosticsHandler h) {
            out.put(primary, data.copyByteData());
            single &= all.size() == 1;
        }

        @Override public boolean combineSyntheticClassesWithPrimaryClass() {
            return combine;
        }

        @Override public void finished(DiagnosticsHandler h) {}

        void addTo(List<byte[]> reply) {
            reply.add(utf8(Integer.toString(out.size())));
            out.forEach((k, v) -> {
                reply.add(utf8(k));
                reply.add(v);
            });
        }
    }

    private static void run(D8Command.Builder b, Diagnostics d) throws Exception {
        try {
            D8.run(b.build(), POOL);
        } catch (Exception e) {
            if (d.errors.length() > 0) throw new Exception(d.errors.toString(), e);
            throw e;
        }
    }

    /** The options of AGP's D8DexArchiveBuilder. */
    private static final class Options {
        final int minApi;
        final Set<String> flags;
        final List<String> boot, classpath, config;

        Options(Fields a) {
            minApi = a.number();
            flags = Set.copyOf(a.list());
            boot = a.list();
            classpath = a.list();
            config = a.list();
        }
    }

    /**
     * Class files to dex, with the options in the same order as AGP, then to one dex per
     * class. archives gets what AGP would have written (a class together with its
     * synthetics), classes the separate classes.
     */
    private static void dex(Options o, List<byte[]> files, Collector archives, Collector classes) throws Exception {
        archives(o, files, archives);
        split(o.minApi, o.flags.contains("merged") ? merge(o.minApi, archives.out.values()) : archives.out.values(), classes);
    }

    /** For classes that go to the device and are not compared: one dex per class. */
    private static Collector quickDex(Options o, List<byte[]> files) throws Exception {
        Collector archives = new Collector(true), classes = new Collector(false);
        if (files.isEmpty()) return archives;
        archives(o, files, archives);
        if (archives.single) return archives; // no lambdas or the like: they are separate already
        split(o.minApi, archives.out.values(), classes);
        return classes;
    }

    private static void archives(Options o, List<byte[]> files, Collector archives) throws Exception {
        Diagnostics d = new Diagnostics();
        D8Command.Builder b = D8Command.builder(d);
        for (byte[] f : files) b.addClassProgramData(f, Origin.unknown());
        boolean debug = o.flags.contains("debuggable");
        b.setMode(debug ? CompilationMode.DEBUG : CompilationMode.RELEASE);
        b.setMinApiLevel(o.minApi);
        b.setIntermediate(true);
        b.setProgramConsumer(archives);
        b.setIncludeClassesChecksum(debug);
        b.setEnableVerboseSyntheticNames(true);
        if (debug) {
            b.addAssertionsConfiguration(AssertionsConfiguration.Builder::compileTimeEnableAllAssertions);
        }
        if (o.flags.contains("noOpGlobals")) {
            b.setGlobalSyntheticsConsumer((data, ref, h) -> {});
        }
        if (o.flags.contains("apiModeling")) {
            b.setEnableExperimentalMissingLibraryApiModeling(true);
        }
        if (o.flags.contains("desugaring")) {
            for (String p : o.boot) b.addLibraryResourceProvider(provider(p));
            for (String p : o.classpath) {
                if (Files.exists(Path.of(p))) b.addClasspathResourceProvider(provider(p));
            }
            for (String c : o.config) b.addSpecialLibraryConfiguration(Files.readString(Path.of(c)));
        } else {
            b.setDisableDesugaring(true);
        }
        run(b, d);
    }

    /**
     * What AGP's merge task does to the archives of library modules: no longer intermediate,
     * which drops the annotations that only the build can see.
     */
    private static List<byte[]> merge(int minApi, Iterable<byte[]> dexes) throws Exception {
        TreeMap<Integer, byte[]> out = new TreeMap<>();
        Diagnostics d = new Diagnostics();
        D8Command.Builder b = D8Command.builder(d);
        for (byte[] x : dexes) b.addDexProgramData(x, Origin.unknown());
        b.setMode(CompilationMode.DEBUG);
        b.setMinApiLevel(minApi);
        b.setProgramConsumer(new DexIndexedConsumer() {
            @Override public synchronized void accept(int i, ByteDataView data, Set<String> all, DiagnosticsHandler h) {
                out.put(i, data.copyByteData());
            }

            @Override public void finished(DiagnosticsHandler h) {}
        });
        run(b, d);
        return new ArrayList<>(out.values());
    }

    /** d8 --debug --intermediate --file-per-class */
    private static void split(int minApi, Iterable<byte[]> dexes, Collector classes) throws Exception {
        Diagnostics d = new Diagnostics();
        D8Command.Builder b = D8Command.builder(d);
        for (byte[] x : dexes) b.addDexProgramData(x, Origin.unknown());
        b.setMode(CompilationMode.DEBUG);
        b.setMinApiLevel(minApi);
        b.setIntermediate(true);
        b.setProgramConsumer(classes);
        run(b, d);
    }

    // jars stay open: their index is most of the cost. kun sends private copies of the
    // jars that a build can rewrite in place
    private static final Map<String, ClassFileResourceProvider> archives = new HashMap<>();

    private static synchronized ClassFileResourceProvider provider(String path) throws Exception {
        Path p = Path.of(path);
        if (Files.isDirectory(p)) return DirectoryClassFileProvider.fromDirectory(p);
        BasicFileAttributes st = Files.readAttributes(p, BasicFileAttributes.class);
        String key = path + '|' + st.size() + '|' + st.lastModifiedTime();
        ClassFileResourceProvider c = archives.get(key);
        if (c == null) {
            c = new ArchiveClassFileProvider(p);
            archives.put(key, c);
        }
        return c;
    }
}
