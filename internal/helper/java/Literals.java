import org.jetbrains.org.objectweb.asm.ClassReader;
import org.jetbrains.org.objectweb.asm.ClassWriter;
import org.jetbrains.org.objectweb.asm.Handle;
import org.jetbrains.org.objectweb.asm.Opcodes;
import org.jetbrains.org.objectweb.asm.Type;
import org.jetbrains.org.objectweb.asm.tree.AbstractInsnNode;
import org.jetbrains.org.objectweb.asm.tree.ClassNode;
import org.jetbrains.org.objectweb.asm.tree.FieldInsnNode;
import org.jetbrains.org.objectweb.asm.tree.IincInsnNode;
import org.jetbrains.org.objectweb.asm.tree.InsnNode;
import org.jetbrains.org.objectweb.asm.tree.IntInsnNode;
import org.jetbrains.org.objectweb.asm.tree.InvokeDynamicInsnNode;
import org.jetbrains.org.objectweb.asm.tree.JumpInsnNode;
import org.jetbrains.org.objectweb.asm.tree.LabelNode;
import org.jetbrains.org.objectweb.asm.tree.LdcInsnNode;
import org.jetbrains.org.objectweb.asm.tree.LineNumberNode;
import org.jetbrains.org.objectweb.asm.tree.LocalVariableNode;
import org.jetbrains.org.objectweb.asm.tree.LookupSwitchInsnNode;
import org.jetbrains.org.objectweb.asm.tree.MethodInsnNode;
import org.jetbrains.org.objectweb.asm.tree.MethodNode;
import org.jetbrains.org.objectweb.asm.tree.MultiANewArrayInsnNode;
import org.jetbrains.org.objectweb.asm.tree.TableSwitchInsnNode;
import org.jetbrains.org.objectweb.asm.tree.TryCatchBlockNode;
import org.jetbrains.org.objectweb.asm.tree.TypeInsnNode;
import org.jetbrains.org.objectweb.asm.tree.VarInsnNode;
import org.jetbrains.org.objectweb.asm.tree.analysis.Analyzer;
import org.jetbrains.org.objectweb.asm.tree.analysis.AnalyzerException;
import org.jetbrains.org.objectweb.asm.tree.analysis.Frame;
import org.jetbrains.org.objectweb.asm.tree.analysis.SourceInterpreter;
import org.jetbrains.org.objectweb.asm.tree.analysis.SourceValue;

import java.nio.charset.StandardCharsets;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Deque;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;

/**
 * Changes literals of a Kotlin file directly in its compiled classes, and compares classes
 * regardless of source positions.
 *
 * <p>An edit qualifies if the old and the new text differ in literals only. The constant a
 * literal became is found by its line and value. That is only certain if as many constants
 * with that value belong to the line as literals do, once everything the compilers add by
 * themselves is left out; whenever it is not certain the edit is refused, and the real
 * compiler gets it.
 */
final class Literals {
    private Literals() {}

    /** The edit has to be compiled; the message says why, as a part of a sentence. */
    static final class Refused extends Exception {
        private static final long serialVersionUID = 1;

        Refused(String why) {
            super(why, null, false, false);
        }
    }

    // ---- Kotlin source -------------------------------------------------------------------

    /**
     * A literal, or one constant piece of a string template. kind: S string, I int, J long,
     * F float, D double, Z boolean.
     */
    static final class Tok {
        char kind;
        Object val; // String, Long (I and J), Float, Double, Boolean
        int line, start, end;
        int first, last; // items; the whole string's for a piece of a template
        boolean piece; // of a template with other parts
        boolean fixed; // in an annotation or a `const val`: copies are elsewhere
        boolean negative; // the minus sign before it is part of the constant
        String doubt; // why its constant cannot be known

        Object constant() {
            if (!negative) return val;
            if (val instanceof Long) return -(Long) val;
            if (val instanceof Float) return -(Float) val;
            return -(Double) val;
        }

        String key() {
            return key(kind, constant());
        }

        static String key(char kind, Object v) {
            return kind + ":" + v;
        }

        public String toString() {
            String s = val.toString().replace("\n", "\\n");
            if (kind == 'S') s = '"' + s + '"';
            return s.length() > 40 ? s.substring(0, 39) + "…" : s;
        }
    }

    /** A lexical element: i identifier, o operator, l literal, c character, n line break. */
    static final class Item {
        final char type;
        final String text;

        Item(char type, String text) {
            this.type = type;
            this.text = text;
        }

        boolean is(String s) {
            return type == 'o' && text.equals(s);
        }
    }

    // calls that the compiler evaluates itself if everything is constant
    private static final Set<String> FOLDED = Set.of("toByte", "toShort", "toInt", "toLong", "toFloat", "toDouble",
            "toChar", "toString", "toUByte", "toUShort", "toUInt", "toULong", "plus", "minus", "times", "div", "rem", "mod",
            "floorDiv", "inc", "dec", "unaryMinus", "unaryPlus", "not", "inv", "shl", "shr", "ushr", "and", "or", "xor",
            "compareTo", "equals", "code", "length", "get", "trimIndent", "trimMargin", "rangeTo", "rangeUntil", "until",
            "downTo", "step");
    private static final Set<String> INFIX = Set.of("shl", "shr", "ushr", "and", "or", "xor");
    private static final Set<String> RANGE = Set.of("until", "downTo", "step");
    private static final Set<String> OPERATORS = Set.of("+", "-", "*", "/", "%", "<", ">", "<=", ">=", "==", "!=", "===", "!==");
    private static final Set<String> UNITS = Set.of("dp", "sp", "em");
    // what makes the compiler load 0 or 1 without a literal in the source
    private static final Set<String> LOGIC = Set.of("&&", "||", "!", "<", ">", "<=", ">=", "==", "!=", "===", "!==", "?:", "?.");
    private static final Set<String> LOGIC_WORDS = Set.of("if", "when", "in", "is", "while", "for", "try", "do");
    private static final String[] LONG_OPERATORS = {"===", "!==", "..<", "->", "..", "&&", "||", "==", "!=", "<=", ">=",
            "?:", "?.", "!!", "::", "+=", "-=", "*=", "/=", "%=", "++", "--"};

    static final class Source {
        final String s;
        final List<Tok> toks = new ArrayList<>();
        final List<Item> items = new ArrayList<>();
        /** Everything except the literals; also what the lines are made of. */
        final StringBuilder rest = new StringBuilder();
        final Set<Integer> logicLines = new HashSet<>(), rangeLines = new HashSet<>();
        private int i, line = 1;
        private boolean constant;
        private int annotation = -1, depth;
        /** Names of `const val`s that do not look like one: of the caller's, and those in this file. */
        private final Set<String> consts;

        Source(String s) throws Refused {
            this(s, Set.of());
        }

        Source(String s, Set<String> known) throws Refused {
            this.s = s;
            consts = new HashSet<>(known);
            code(false);
            if (i < s.length()) throw new Refused("unbalanced braces");
            for (int k = 2; k < items.size(); k++) {
                if (get(k).type == 'i' && get(k - 1).text.equals("val") && get(k - 2).text.equals("const")) consts.add(name(k));
            }
            for (Tok t : toks) context(t);
        }

        private char at(int k) {
            return k >= 0 && k < s.length() ? s.charAt(k) : 0;
        }

        private void item(char type, String text) {
            items.add(new Item(type, text));
        }

        private void space() {
            int n = rest.length();
            if (n > 0 && rest.charAt(n - 1) != ' ' && rest.charAt(n - 1) != '\n') rest.append(' ');
        }

        private void newline() {
            line++;
            int n = rest.length();
            if (n > 0 && rest.charAt(n - 1) == ' ') rest.setLength(n - 1);
            rest.append('\n');
        }

        private static boolean letter(char c) {
            return c == '_' || Character.isLetter(c);
        }

        private static boolean part(char c) {
            return letter(c) || Character.isDigit(c);
        }

        private static boolean digit(char c) {
            return c >= '0' && c <= '9';
        }

        private void code(boolean nested) throws Refused {
            int braces = 0;
            while (i < s.length()) {
                char c = s.charAt(i);
                if (c == '\n') {
                    newline();
                    item('n', "\n");
                    i++;
                } else if (Character.isWhitespace(c)) {
                    space();
                    i++;
                } else if (c == '/' && at(i + 1) == '/') {
                    while (i < s.length() && s.charAt(i) != '\n') i++;
                } else if (c == '/' && at(i + 1) == '*') {
                    comment();
                } else if (c == '"') {
                    if (at(i - 1) == '$') throw new Refused("a string with its own number of dollar signs");
                    string();
                } else if (c == '\'') {
                    int b = i++;
                    while (i < s.length() && s.charAt(i) != '\'' && s.charAt(i) != '\n') i += s.charAt(i) == '\\' ? 2 : 1;
                    i = Math.min(i + 1, s.length());
                    rest.append(s, b, i);
                    item('c', s.substring(b, i));
                } else if (c == '`') {
                    int b = i++;
                    while (i < s.length() && s.charAt(i) != '`' && s.charAt(i) != '\n') i++;
                    i = Math.min(i + 1, s.length());
                    rest.append(s, b, i);
                    item('i', s.substring(b, i));
                } else if (letter(c)) {
                    word();
                } else if (digit(c) || c == '.' && digit(at(i + 1)) && !part(at(i - 1)) && ")]}\"'`".indexOf(at(i - 1)) < 0) {
                    number();
                } else {
                    if (nested && c == '{') braces++;
                    if (nested && c == '}' && braces-- == 0) return;
                    if (c == '@' && !part(at(i - 1)) && at(i - 1) != '`') {
                        annotation();
                        continue;
                    }
                    operator();
                }
            }
            if (nested) throw new Refused("an unfinished string template");
        }

        private void comment() {
            int d = 0;
            space(); // it separates words
            do {
                if (at(i) == '/' && at(i + 1) == '*') {
                    d++;
                    i += 2;
                } else if (at(i) == '*' && at(i + 1) == '/') {
                    d--;
                    i += 2;
                } else {
                    if (at(i) == '\n') newline();
                    i++;
                }
            } while (d > 0 && i < s.length());
        }

        private void word() throws Refused {
            int b = i;
            while (part(at(i))) i++;
            String w = s.substring(b, i);
            switch (w) {
                case "true":
                case "false":
                    literal('Z', w.equals("true"), b);
                    return;
                case "const":
                    constant = true;
                    break;
                case "val":
                case "import":
                    break;
                case "var":
                case "fun":
                case "class":
                case "object":
                    constant = false;
                    break;
                case "inline":
                    throw new Refused("the file has inline functions, their code is copied elsewhere");
                default:
            }
            if (w.equals("val") && !wasConst()) constant = false;
            if (LOGIC_WORDS.contains(w)) logicLines.add(line);
            if (RANGE.contains(w)) rangeLines.add(line);
            rest.append(w);
            item('i', w);
        }

        private boolean wasConst() {
            for (int k = items.size() - 1; k >= 0 && k >= items.size() - 3; k--) {
                if (items.get(k).text.equals("const")) return true;
            }
            return false;
        }

        /** "@Name(" … ")", "@file:Name(" … ")", "@[" … "]". */
        private void annotation() {
            int b = i++;
            while (part(at(i)) || at(i) == '.' || at(i) == ':') i++;
            rest.append(s, b, i);
            item('i', s.substring(b, i));
            if ((at(i) == '(' || at(i) == '[') && annotation < 0) annotation = depth;
        }

        private void operator() {
            for (String op : LONG_OPERATORS) {
                if (s.startsWith(op, i)) {
                    if (LOGIC.contains(op)) logicLines.add(line);
                    if (op.startsWith("..")) rangeLines.add(line);
                    rest.append(op);
                    item('o', op);
                    i += op.length();
                    return;
                }
            }
            char c = s.charAt(i++);
            if (c == '(' || c == '[') depth++;
            if ((c == ')' || c == ']') && --depth == annotation) annotation = -1;
            String op = String.valueOf(c);
            if (LOGIC.contains(op)) logicLines.add(line);
            rest.append(c);
            item('o', op);
        }

        private Tok literal(char kind, Object val, int start) {
            Tok t = new Tok();
            t.kind = kind;
            t.val = val;
            t.line = line;
            t.start = start;
            t.end = i;
            t.fixed = constant || annotation >= 0;
            t.first = t.last = items.size();
            toks.add(t);
            item('l', "");
            rest.append('\u0001').append(kind);
            return t;
        }

        private void number() {
            int b = i;
            char x = at(i + 1);
            if (at(i) == '0' && (x == 'x' || x == 'X' || x == 'b' || x == 'B')) {
                int radix = x == 'x' || x == 'X' ? 16 : 2;
                i += 2;
                int d = i;
                while (Character.digit(at(i), radix) >= 0 || at(i) == '_') i++;
                integer(b, s.substring(d, i), radix);
                return;
            }
            boolean real = false;
            while (digit(at(i)) || at(i) == '_') i++;
            if (at(i) == '.' && digit(at(i + 1))) {
                real = true;
                i++;
                while (digit(at(i)) || at(i) == '_') i++;
            }
            if ((at(i) == 'e' || at(i) == 'E') && (digit(at(i + 1)) || (at(i + 1) == '-' || at(i + 1) == '+') && digit(at(i + 2)))) {
                real = true;
                i += 2;
                while (digit(at(i)) || at(i) == '_') i++;
            }
            String t = s.substring(b, i).replace("_", "");
            if (at(i) == 'f' || at(i) == 'F') {
                i++;
                literal('F', Float.parseFloat(t), b);
            } else if (real) {
                literal('D', Double.parseDouble(t), b);
            } else {
                integer(b, t, 10);
            }
        }

        private void integer(int start, String digits, int radix) {
            boolean unsigned = false, wide = false;
            for (; at(i) == 'u' || at(i) == 'U' || at(i) == 'L'; i++) {
                if (at(i) == 'L') wide = true;
                else unsigned = true;
            }
            try {
                long v = Long.parseLong(digits.replace("_", ""), radix);
                if (!unsigned) {
                    literal(wide || v > Integer.MAX_VALUE ? 'J' : 'I', v, start);
                    return;
                }
            } catch (NumberFormatException e) {
                // the compiler's business
            }
            rest.append(s, start, i);
            item('l', "");
        }

        private void string() throws Refused {
            boolean raw = at(i + 1) == '"' && at(i + 2) == '"';
            int from = toks.size(), first = items.size();
            item('l', "");
            i += raw ? 3 : 1;
            rest.append(raw ? "\"\"\"" : "\"");
            StringBuilder text = new StringBuilder();
            int begin = i, at = line;
            boolean template = false;
            while (true) {
                if (i >= s.length() || !raw && s.charAt(i) == '\n') throw new Refused("an unfinished string");
                char c = s.charAt(i);
                if (c == '"' && (!raw || at(i + 1) == '"' && at(i + 2) == '"')) {
                    while (raw && at(i + 3) == '"') { // quotes at the end belong to the text
                        text.append('"');
                        i++;
                    }
                    piece(text, begin, at);
                    i += raw ? 3 : 1;
                    rest.append(raw ? "\"\"\"" : "\"");
                    break;
                }
                if (c == '\\' && !raw) {
                    escape(text);
                    continue;
                }
                if (c == '$' && (at(i + 1) == '{' || letter(at(i + 1)) || at(i + 1) == '`')) {
                    template = true;
                    piece(text, begin, at);
                    if (at(i + 1) == '{') {
                        i += 2;
                        rest.append("${");
                        item('o', "${");
                        code(true);
                        i++;
                        rest.append('}');
                        item('o', "}");
                    } else {
                        int b = i++;
                        if (at(i) == '`') {
                            i++;
                            while (i < s.length() && s.charAt(i) != '`') i++;
                            i++;
                        } else {
                            while (part(at(i))) i++;
                        }
                        rest.append(s, b, Math.min(i, s.length()));
                    }
                    text.setLength(0);
                    begin = i;
                    at = line;
                    continue;
                }
                if (c == '\n') line++; // the text's, compared with it
                text.append(c);
                i++;
            }
            int last = first;
            if (template) {
                last = items.size();
                item('l', "");
            }
            for (Tok t : toks.subList(from, toks.size())) {
                if (t.first != -1) continue; // of the code inside
                t.first = first;
                t.last = last;
                t.piece = template;
            }
        }

        private void piece(StringBuilder text, int begin, int at) {
            Tok t = new Tok();
            t.kind = 'S';
            t.val = text.toString();
            t.line = at;
            t.start = begin;
            t.end = i;
            t.fixed = constant || annotation >= 0;
            t.first = -1;
            toks.add(t);
            rest.append("\u0001S");
        }

        private void escape(StringBuilder text) throws Refused {
            char e = at(i + 1);
            i += 2;
            switch (e) {
                case 'n': text.append('\n'); return;
                case 't': text.append('\t'); return;
                case 'r': text.append('\r'); return;
                case 'b': text.append('\b'); return;
                case '\\': case '"': case '\'': case '$': text.append(e); return;
                case 'u':
                    try {
                        text.append((char) Integer.parseInt(s.substring(i, i + 4), 16));
                        i += 4;
                        return;
                    } catch (RuntimeException x) {
                        break;
                    }
                default:
            }
            throw new Refused("an illegal escape");
        }

        private Item get(int k) {
            return k >= 0 && k < items.size() ? items.get(k) : new Item('n', "\n");
        }

        private int skip(int k, int step) {
            while (k >= 0 && k < items.size() && items.get(k).type == 'n') k += step;
            return k;
        }

        private String name(int k) {
            return get(k).text.replace("`", "");
        }

        /** Can the operand that starts (or ends, step -1) at item k be a constant? */
        private boolean constantAt(int k, int step) {
            Item x = get(k);
            switch (x.type) {
                case 'l':
                case 'c':
                    // "5.dp" is not one
                    return !(step > 0 && get(k + 1).is(".") && !FOLDED.contains(get(k + 2).text));
                case 'i':
                    if (Character.isUpperCase(x.text.charAt(0)) || step < 0 && FOLDED.contains(x.text) || consts.contains(name(k))) return true;
                    for (; step > 0 && get(k + 1).is("."); k += 2) if (consts.contains(name(k + 2))) return true; // a.b.name
                    return false;
                default:
                    return x.is("(") && step > 0 || x.is(")") && step < 0 || x.is("-") || x.is("+");
            }
        }

        private static boolean operator(Item x) {
            return x.type == 'o' && OPERATORS.contains(x.text) || x.type == 'i' && INFIX.contains(x.text);
        }

        /** Looks at what surrounds the literal. */
        private void context(Tok t) {
            int l = t.first - 1, r = t.last + 1;
            Item next = get(r);
            boolean member = next.is(".") || next.is("?.") || next.is("!!");
            if (t.kind != 'S' && t.kind != 'Z' && get(l).is("-") && at(t.start - 1) == '-') {
                Item before = get(l - 1);
                boolean unary;
                switch (before.type) {
                    case 'o': unary = !(before.is(")") || before.is("]") || before.is("}") || before.is("!!")); break;
                    case 'i': unary = Set.of("return", "else", "in", "throw").contains(before.text) || INFIX.contains(before.text); break;
                    case 'n': unary = true; t.doubt = "a sign at the start of a line"; break;
                    default: unary = false;
                }
                if (unary) {
                    t.negative = !member; // -5.dp is -(5.dp)
                    l--;
                }
            }
            if (t.fixed) t.doubt = "constants are copied to where they are used";
            if (member && FOLDED.contains(get(r + 1).text)) t.doubt = "the compiler may evaluate the expression around it";
            int a = skip(l, -1), b = skip(r, 1);
            if (operator(get(a)) && constantAt(skip(a - 1, -1), -1) || !member && operator(get(b)) && constantAt(skip(b + 1, 1), 1)
                    || get(l).is("(") && next.is(")") && !callee(get(l - 1))) {
                t.doubt = "the compiler may evaluate the expression around it";
            }
            // CONSTANT.and(5)
            if (get(l).is("(") && next.is(")") && FOLDED.contains(get(l - 1).text) && get(l - 2).is(".") && constantAt(l - 3, -1)) {
                t.doubt = "the compiler may evaluate the expression around it";
            }
            if (t.kind == 'I' && label(l, r)) t.doubt = "a branch of a `when`";
            if (t.kind == 'S' || t.kind == 'F' || t.kind == 'D') return;
            if (t.kind == 'Z') {
                Item p = get(l);
                boolean alone = (p.is("(") || p.is(",") || p.is("=")) && (next.is(")") || next.is(",") || next.is("}") || next.type == 'n');
                if (!alone || logicLines.contains(t.line)) t.doubt = "a condition";
            } else if (rangeLines.contains(t.line)) {
                t.doubt = "a range";
            }
        }

        /**
         * "1, 2 ->": three branches or more become a table, and their numbers are nowhere in
         * the code; l and r are the items around the number.
         */
        private boolean label(int l, int r) {
            Item p = get(l);
            if (!(p.type == 'n' || p.is("{") || p.is(",") || p.is(";"))) return false;
            while (true) {
                Item x = get(r);
                if (x.is("->")) return true;
                if (x.is(",")) r = skip(r + 1, 1);
                else if (r < items.size() && (x.type == 'l' || x.type == 'i' || x.type == 'c' || x.is(".") || x.is("-"))) r++;
                else return false;
            }
        }

        private static boolean callee(Item x) {
            return x.type == 'i' && !Set.of("return", "else", "in", "if", "while", "when", "throw").contains(x.text) || x.is(">") || x.is(")") || x.is("]") || x.is("}");
        }

        boolean unit(Tok t) {
            return get(t.last + 1).is(".") && UNITS.contains(get(t.last + 2).text);
        }

        /** A named argument whose value is a bare constant and the like: those may be loaded in another order. */
        boolean reordered(Tok t) {
            if (get(t.first - (t.negative ? 2 : 1)).is("=") && !unit(t)) return true;
            // `a in b` is b.contains(a)
            for (int i = t.first; i >= 0 && get(i).type != 'n'; i--) if (get(i).type == 'i' && get(i).text.equals("in")) return true;
            for (int i = t.last; get(i).type != 'n'; i++) if (get(i).type == 'i' && get(i).text.equals("in")) return true;
            return false;
        }
    }

    // ---- classes -------------------------------------------------------------------------

    static final class Cls {
        final String name; // path of the class file
        final byte[] data; // as it was read
        final ClassNode node = new ClassNode();

        Cls(String name, byte[] b) {
            this.name = name;
            data = b;
            new ClassReader(b).accept(node, 0);
        }

        byte[] bytes() {
            ClassWriter w = new ClassWriter(0);
            node.accept(w);
            return w.toByteArray();
        }
    }

    private static final String COMPOSER = "androidx/compose/runtime/Composer";
    private static final Type COMPOSER_TYPE = Type.getObjectType(COMPOSER);

    static boolean composable(MethodNode m) {
        return m.desc.contains("L" + COMPOSER + ";");
    }

    /** What an instruction pushes as a constant: kind and value like a Tok, null if none. */
    static Object[] constant(AbstractInsnNode n) {
        int o = n.getOpcode();
        if (o >= Opcodes.ICONST_M1 && o <= Opcodes.ICONST_5) return new Object[] {'I', (long) (o - Opcodes.ICONST_0)};
        if (o == Opcodes.LCONST_0 || o == Opcodes.LCONST_1) return new Object[] {'J', (long) (o - Opcodes.LCONST_0)};
        if (o >= Opcodes.FCONST_0 && o <= Opcodes.FCONST_2) return new Object[] {'F', (float) (o - Opcodes.FCONST_0)};
        if (o == Opcodes.DCONST_0 || o == Opcodes.DCONST_1) return new Object[] {'D', (double) (o - Opcodes.DCONST_0)};
        if (o == Opcodes.BIPUSH || o == Opcodes.SIPUSH) return new Object[] {'I', (long) ((IntInsnNode) n).operand};
        if (n instanceof LdcInsnNode) {
            Object c = ((LdcInsnNode) n).cst;
            if (c instanceof Integer) return new Object[] {'I', (long) (Integer) c};
            if (c instanceof Long) return new Object[] {'J', c};
            if (c instanceof Float) return new Object[] {'F', c};
            if (c instanceof Double) return new Object[] {'D', c};
            if (c instanceof String) return new Object[] {'S', c};
        }
        return null;
    }

    static AbstractInsnNode push(char kind, Object v) {
        if (kind == 'I') {
            int x = (int) (long) (Long) v;
            if (x >= -1 && x <= 5) return new InsnNode(Opcodes.ICONST_0 + x);
            if (x == (byte) x) return new IntInsnNode(Opcodes.BIPUSH, x);
            if (x == (short) x) return new IntInsnNode(Opcodes.SIPUSH, x);
            return new LdcInsnNode(x);
        }
        if (kind == 'J' && ((Long) v == 0 || (Long) v == 1)) return new InsnNode(Opcodes.LCONST_0 + (int) (long) (Long) v);
        if (kind == 'F') {
            for (int i = 0; i < 3; i++) if (v.equals((float) i)) return new InsnNode(Opcodes.FCONST_0 + i);
        }
        if (kind == 'D') {
            for (int i = 0; i < 2; i++) if (v.equals((double) i)) return new InsnNode(Opcodes.DCONST_0 + i);
        }
        return new LdcInsnNode(v);
    }

    /** Who takes a constant from the stack. */
    static final class Use {
        final AbstractInsnNode by;
        final int arg; // of a call, without the receiver (that is -1); operand of others
        final boolean choice; // another value may be there instead

        Use(AbstractInsnNode by, int arg, boolean choice) {
            this.by = by;
            this.arg = arg;
            this.choice = choice;
        }
    }

    /** The constants of one method and what they are for. */
    static final class Flow {
        final MethodNode m;
        final Map<AbstractInsnNode, List<Use>> uses = new IdentityHashMap<>();
        final Map<AbstractInsnNode, SourceValue[]> args = new IdentityHashMap<>();
        final Map<AbstractInsnNode, SourceValue> loads = new IdentityHashMap<>(); // the variable of each load

        Flow(String owner, MethodNode m) throws Refused {
            this.m = m;
            Frame<SourceValue>[] frames;
            try {
                frames = new Analyzer<>(new SourceInterpreter()).analyze(owner, m);
            } catch (AnalyzerException e) {
                throw new Refused("the code of " + m.name + " is not understood");
            }
            for (int i = 0; i < frames.length; i++) {
                AbstractInsnNode n = m.instructions.get(i);
                Frame<SourceValue> f = frames[i];
                if (f != null && n.getOpcode() >= Opcodes.ILOAD && n.getOpcode() <= Opcodes.ALOAD) loads.put(n, f.getLocal(((VarInsnNode) n).var));
                int k = f == null ? 0 : pops(n);
                if (k == 0) continue;
                SourceValue[] a = new SourceValue[k];
                int shift = n instanceof MethodInsnNode && n.getOpcode() != Opcodes.INVOKESTATIC ? 1 : 0;
                for (int j = 0; j < k; j++) {
                    a[j] = f.getStack(f.getStackSize() - k + j);
                    for (AbstractInsnNode src : a[j].insns) {
                        if (constant(src) != null) {
                            uses.computeIfAbsent(src, x -> new ArrayList<>()).add(new Use(n, j - shift, a[j].insns.size() > 1));
                        }
                    }
                }
                args.put(n, a);
            }
        }

        private static int pops(AbstractInsnNode n) {
            int o = n.getOpcode();
            if (n instanceof MethodInsnNode) return Type.getArgumentTypes(((MethodInsnNode) n).desc).length + (o == Opcodes.INVOKESTATIC ? 0 : 1);
            if (n instanceof InvokeDynamicInsnNode) return Type.getArgumentTypes(((InvokeDynamicInsnNode) n).desc).length;
            if (o >= Opcodes.ISTORE && o <= Opcodes.ASTORE) return 1;
            if (o >= Opcodes.IASTORE && o <= Opcodes.SASTORE) return 3;
            if (o >= Opcodes.IALOAD && o <= Opcodes.SALOAD) return 2;
            if (o >= Opcodes.INEG && o <= Opcodes.DNEG || o >= Opcodes.I2L && o <= Opcodes.I2S) return 1;
            if (o >= Opcodes.IADD && o <= Opcodes.LXOR || o >= Opcodes.LCMP && o <= Opcodes.DCMPG) return 2;
            if (o >= Opcodes.IF_ICMPEQ && o <= Opcodes.IF_ACMPNE || o == Opcodes.PUTFIELD) return 2;
            if (o >= Opcodes.IFEQ && o <= Opcodes.IFLE || o >= Opcodes.IRETURN && o <= Opcodes.ARETURN || o == Opcodes.PUTSTATIC
                    || o == Opcodes.TABLESWITCH || o == Opcodes.LOOKUPSWITCH || o == Opcodes.DUP || o == Opcodes.DUP2 || o == Opcodes.POP
                    || o == Opcodes.NEWARRAY || o == Opcodes.ANEWARRAY || o == Opcodes.CHECKCAST) return 1;
            return 0;
        }

        /** The name of a local variable; its range starts right after the first store. */
        String local(VarInsnNode v) {
            if (m.localVariables == null) return "";
            Set<LabelNode> after = new HashSet<>();
            for (AbstractInsnNode n = v.getNext(); n != null && n.getOpcode() < 0; n = n.getNext()) {
                if (n instanceof LabelNode) after.add((LabelNode) n);
            }
            int at = m.instructions.indexOf(v);
            for (LocalVariableNode x : m.localVariables) {
                if (x.index == v.var && (after.contains(x.start) || m.instructions.indexOf(x.start) <= at && at < m.instructions.indexOf(x.end))) return x.name;
            }
            return "";
        }

        /** The value of an int argument, null if it is not a single constant. */
        Long number(SourceValue v) {
            if (v.insns.size() != 1) return null;
            Object[] c = constant(v.insns.iterator().next());
            return c != null && (char) c[0] == 'I' ? (Long) c[1] : null;
        }

        /** The type the consumer declares, null if it has none. */
        Type type(Use u) {
            if (u.by instanceof MethodInsnNode && u.arg >= 0) return Type.getArgumentTypes(((MethodInsnNode) u.by).desc)[u.arg];
            if (u.by instanceof InvokeDynamicInsnNode) return Type.getArgumentTypes(((InvokeDynamicInsnNode) u.by).desc)[u.arg];
            if (u.by.getOpcode() == Opcodes.PUTFIELD || u.by.getOpcode() == Opcodes.PUTSTATIC) return Type.getType(((FieldInsnNode) u.by).desc);
            if (u.by.getOpcode() >= Opcodes.IRETURN && u.by.getOpcode() <= Opcodes.ARETURN) return Type.getReturnType(m.desc);
            if (u.by instanceof VarInsnNode && m.localVariables != null) {
                String name = local((VarInsnNode) u.by);
                for (LocalVariableNode x : m.localVariables) {
                    if (x.index == ((VarInsnNode) u.by).var && x.name.equals(name)) return Type.getType(x.desc);
                }
            }
            return null;
        }
    }

    private static final int USER = 0, GENERATED = 1, POSITION = 2, UNSURE = 3;

    /**
     * What a use of a constant says about where it comes from: the source (USER), one of the
     * compilers (GENERATED), a compiler and it depends on source positions (POSITION).
     */
    private static int origin(Flow f, Use u, Object[] c) {
        char kind = (char) c[0];
        if (u.by instanceof VarInsnNode) {
            return f.local((VarInsnNode) u.by).startsWith("$i$") ? GENERATED : USER; // marks inlined code
        }
        if (u.by.getOpcode() == Opcodes.PUTFIELD) {
            FieldInsnNode p = (FieldInsnNode) u.by;
            return p.name.equals("label") && p.desc.equals("I") ? GENERATED : USER; // of a coroutine
        }
        if (!(u.by instanceof MethodInsnNode)) {
            int o = u.by.getOpcode();
            // sizes and indices of arrays: of a vararg, of `val (a, b) = array`, or somebody's own
            if (kind == 'I' && (o == Opcodes.NEWARRAY || o == Opcodes.ANEWARRAY || u.arg == 1 && (o >= Opcodes.IALOAD && o <= Opcodes.SALOAD
                    || o >= Opcodes.IASTORE && o <= Opcodes.SASTORE))) return UNSURE;
            // "$changed and 14"
            SourceValue[] a = f.args.get(u.by);
            if (kind == 'I' && a != null && a.length == 2) {
                for (AbstractInsnNode n : a[1 - u.arg].insns) {
                    if (n instanceof VarInsnNode && f.local((VarInsnNode) n).startsWith("$")) return GENERATED;
                    if (n.getOpcode() == Opcodes.IAND && composable(f.m)) return GENERATED;
                }
                if (u.by.getOpcode() == Opcodes.IOR && composable(f.m)) return GENERATED;
            }
            return USER;
        }
        MethodInsnNode call = (MethodInsnNode) u.by;
        if (u.arg < 0) return USER;
        Type[] types = Type.getArgumentTypes(call.desc);
        String name = call.name;
        if (call.owner.startsWith("androidx/compose/runtime/")) {
            if (name.startsWith("start") && call.owner.equals(COMPOSER) && kind == 'I') return POSITION;
            if (name.startsWith("sourceInformation") || name.equals("traceEventStart")) {
                return kind == 'S' || u.arg <= 1 && types[u.arg] == Type.INT_TYPE && (name.startsWith("source") || u.arg == 0) ? POSITION : GENERATED;
            }
            if (name.startsWith("composableLambda") || name.startsWith("rememberComposableLambda")) {
                if (types[u.arg] == Type.INT_TYPE) {
                    for (int i = 0; i < u.arg; i++) if (types[i] == Type.INT_TYPE) return GENERATED;
                    return POSITION;
                }
                return GENERATED;
            }
            if (name.equals("shouldExecute") || name.equals("updateChangedFlags") || name.equals("skip")) return GENERATED;
        }
        if (call.owner.equals("kotlin/jvm/internal/Intrinsics") && (name.startsWith("check") || name.startsWith("throw"))) return GENERATED;
        if (name.equals("access$startRestartGroup")) return POSITION;
        int composer = Arrays.asList(types).lastIndexOf(COMPOSER_TYPE);
        SourceValue[] args = f.args.get(call);
        int shift = args.length - types.length;
        if (composer >= 0) {
            if (u.arg > composer) return GENERATED;
            int params = composer + (call.getOpcode() == Opcodes.INVOKESTATIC ? 0 : 1);
            int masks = types.length - composer - 1 - (composer == 0 ? 1 : (params + 9) / 10);
            return masks <= 0 ? USER : defaulted(f, args, shift, types.length - masks, 31, u.arg, c, composer);
        }
        boolean constructor = name.equals("<init>");
        if (types.length > 1 && (name.endsWith("$default") || constructor && types[types.length - 1].getDescriptor().equals("Lkotlin/jvm/internal/DefaultConstructorMarker;"))) {
            int end = types.length - 1, masks = (end + 32) / 33;
            if (u.arg >= end - masks) return GENERATED;
            return defaulted(f, args, shift, end - masks, 32, u.arg, c, end - masks);
        }
        return USER;
    }

    /**
     * An omitted argument is passed as zero, with its bit set in a mask. Receivers are among the
     * arguments but have no bit, and their number is not known here.
     */
    private static int defaulted(Flow f, SourceValue[] args, int shift, int mask, int bits, int arg, Object[] c, int params) {
        Object v = c[1];
        if (v instanceof String || ((Number) v).doubleValue() != 0) return USER;
        boolean yes = false, no = false;
        for (int receivers = 0; receivers <= 2 && receivers <= arg; receivers++) {
            int bit = arg - receivers;
            int at = shift + mask + bit / bits;
            Long m = at < args.length ? f.number(args[at]) : null;
            if (m == null) return UNSURE;
            if ((m >> bit % bits & 1) != 0) yes = true;
            else no = true;
        }
        return yes && no ? UNSURE : yes ? GENERATED : USER;
    }

    /** A constant that is in the code because of a literal. */
    static final class Site {
        Cls cls;
        MethodNode m;
        Flow flow;
        AbstractInsnNode at;
        int piece = -1; // of a string concatenation
        boolean character; // a piece of one character
        boolean unsure;
        List<Use> uses = List.of();
    }

    /** The sites on the lines of interest, by line and key. */
    static Map<Integer, Map<String, List<Site>>> sites(List<Cls> classes, Set<Integer> lines) throws Refused {
        Map<Integer, Map<String, List<Site>>> out = new HashMap<>();
        for (Cls c : classes) {
            for (MethodNode m : c.node.methods) {
                boolean here = false;
                for (AbstractInsnNode n = m.instructions.getFirst(); n != null && !here; n = n.getNext()) {
                    here = n instanceof LineNumberNode && lines.contains(((LineNumberNode) n).line);
                }
                if (!here) continue;
                Flow f = new Flow(c.node.name, m);
                int line = 0;
                for (AbstractInsnNode n = m.instructions.getFirst(); n != null; n = n.getNext()) {
                    if (n instanceof LineNumberNode) line = ((LineNumberNode) n).line;
                    if (n.getOpcode() < 0 || !lines.contains(line)) continue;
                    Map<String, List<Site>> at = out.computeIfAbsent(line, k -> new HashMap<>());
                    if (concat(n)) {
                        String[] p = recipe(n);
                        for (int i = 0; i < p.length; i++) {
                            if (!p[i].isEmpty()) {
                                Site s = add(at, Tok.key('S', p[i]), c, f, n);
                                s.piece = i;
                            }
                        }
                        continue;
                    }
                    if (n instanceof IincInsnNode) { // "i += 2" has no constant to change
                        long by = ((IincInsnNode) n).incr;
                        add(at, Tok.key('I', by), c, f, n).unsure = true;
                        add(at, Tok.key('I', -by), c, f, n).unsure = true;
                        continue;
                    }
                    Object[] v = constant(n);
                    if (v == null) continue;
                    char kind = (char) v[0];
                    Object val = v[1];
                    List<Use> uses = f.uses.getOrDefault(n, List.of());
                    boolean generated = !uses.isEmpty(), unsure = false, bool = false, character = false;
                    for (Use u : uses) {
                        int o = origin(f, u, v);
                        generated &= o == GENERATED || o == POSITION;
                        unsure |= o == UNSURE;
                        if (kind == 'I') {
                            Type t = f.type(u);
                            bool |= t == Type.BOOLEAN_TYPE;
                            character |= t == Type.CHAR_TYPE;
                            unsure |= bool && u.choice;
                        }
                    }
                    if (generated) continue;
                    if (bool) {
                        kind = 'Z';
                        val = (Long) val != 0;
                    }
                    if (character) {
                        kind = 'S';
                        val = String.valueOf((char) (long) (Long) val);
                    }
                    Site s = add(at, Tok.key(kind, val), c, f, n);
                    s.unsure = unsure;
                    s.character = character;
                    s.uses = uses;
                }
            }
        }
        return out;
    }

    private static Site add(Map<String, List<Site>> at, String key, Cls c, Flow f, AbstractInsnNode n) {
        Site s = new Site();
        s.cls = c;
        s.m = f.m;
        s.flow = f;
        s.at = n;
        at.computeIfAbsent(key, k -> new ArrayList<>()).add(s);
        return s;
    }

    private static boolean concat(AbstractInsnNode n) {
        return n instanceof InvokeDynamicInsnNode && ((InvokeDynamicInsnNode) n).name.equals("makeConcatWithConstants");
    }

    private static String[] recipe(AbstractInsnNode n) {
        return ((String) ((InvokeDynamicInsnNode) n).bsmArgs[0]).split("\u0001", -1);
    }

    // ---- literal edits -------------------------------------------------------------------

    /** One edit: what to do to which site. */
    private static final class Change {
        Site site;
        Tok from, to;
        boolean wide; // an int literal that is a Long in the code
    }

    /** What an edit did to a file's classes. */
    static final class Patch {
        final Set<Cls> classes = new HashSet<>();
        final Set<MethodNode> methods = Collections.newSetFromMap(new IdentityHashMap<>());
        final List<Static> statics = new ArrayList<>();
        /** Running the composables again is enough to see it, and `remember` state lives. */
        boolean direct = true;
        /** With direct: groups of called composables that would take the new value for the old one. */
        final Set<Integer> callees = new TreeSet<>();
        /** With direct: changed functions that are not composable. It depends on their callers. */
        final Set<MethodNode> called = Collections.newSetFromMap(new IdentityHashMap<>());
    }

    /** A static field that was computed from a literal when its class was loaded. */
    static final class Static {
        String owner, field, desc;
        char kind;
        Object value;
        final List<MethodInsnNode> calls = new ArrayList<>(); // each takes the result of the previous
    }

    private static Refused refuse(Tok t, String why) {
        return new Refused("line " + t.line + ", " + t + ": " + why);
    }

    static Patch patch(List<Cls> classes, String before, String after, Lookup lookup) throws Refused {
        return patch(classes, before, after, lookup, Set.of());
    }

    /** consts are names of constants in other files. */
    static Patch patch(List<Cls> classes, String before, String after, Lookup lookup, Set<String> consts) throws Refused {
        Source a = new Source(before, consts), b = new Source(after, consts);
        if (a.toks.size() != b.toks.size() || !a.rest.toString().contentEquals(b.rest)) throw new Refused("more than literals changed");
        List<Tok> edited = new ArrayList<>();
        Map<Tok, Tok> to = new IdentityHashMap<>();
        Set<Integer> lines = new HashSet<>();
        for (int i = 0; i < a.toks.size(); i++) {
            Tok o = a.toks.get(i), n = b.toks.get(i);
            to.put(o, n);
            if (o.line != n.line) throw new Refused("the number of lines changed");
            if (o.kind == n.kind && o.val.equals(n.val) && o.negative == n.negative) continue;
            if (o.kind != n.kind) throw refuse(o, "the type of the literal changed");
            edited.add(o);
            lines.add(o.line);
        }
        Patch p = new Patch();
        if (edited.isEmpty()) return p;
        // a text that got another line break moves everything after it
        if (lineBreaks(a) != lineBreaks(b)) throw new Refused("the number of lines changed");
        Map<Integer, Map<String, List<Site>>> sites = sites(classes, lines);
        List<Change> changes = new ArrayList<>();
        for (Tok t : edited) changes.add(find(a, t, to, sites.getOrDefault(t.line, Map.of())));
        for (Change c : changes) {
            MethodNode m = c.site.m;
            if (composable(m)) p.direct = p.direct && !remembered(c.site.at) && reach(c.site, lookup, p.callees);
            else if (m.name.equals("<clinit>")) continue; // see read
            else if (m.name.equals("<init>")) p.direct = false;
            else p.called.add(m);
        }
        for (Change c : changes) apply(p, c);
        return p;
    }

    private static int lineBreaks(Source s) {
        int n = 0;
        for (Tok t : s.toks) if (t.val instanceof String) for (int i = t.start; i < t.end; i++) if (s.s.charAt(i) == '\n') n++;
        return n;
    }

    private static Change find(Source src, Tok t, Map<Tok, Tok> to, Map<String, List<Site>> at) throws Refused {
        Tok n = to.get(t);
        if (t.doubt != null) throw refuse(t, t.doubt);
        if (n.doubt != null) throw refuse(n, n.doubt);
        if (t.kind == 'I' && !src.unit(t) && ((Long) t.val == 0 || (Long) n.val == 0)) throw refuse(t, "comparisons with 0 are compiled without a constant");
        if (t.piece && (t.val.equals("") || n.val.equals(""))) throw refuse(t, "an empty part of a template is not in the code");
        List<Tok> same = new ArrayList<>(), others = new ArrayList<>();
        for (Tok x : src.toks) {
            if (x.line != t.line) continue;
            if (x.key().equals(t.key())) same.add(x);
            // 5 and 5L
            else if ((t.kind == 'I' || t.kind == 'J') && x.kind == (t.kind == 'I' ? 'J' : 'I') && x.constant().equals(t.constant())) others.add(x);
        }
        List<Site> l = at.getOrDefault(t.key(), List.of());
        Change c = new Change();
        c.from = t;
        c.to = n;
        if (t.kind == 'I' || t.kind == 'J') {
            List<Site> o = at.getOrDefault(Tok.key(t.kind == 'I' ? 'J' : 'I', t.constant()), List.of());
            if (t.kind == 'I' && l.isEmpty() && others.isEmpty()) {
                c.wide = true;
                l = o;
            } else if (o.size() != others.size()) {
                throw refuse(t, "the line has another constant with this value");
            }
        }
        if (l.isEmpty()) throw refuse(t, "its constant was not found");
        if (l.size() != same.size()) throw refuse(t, "the line has another constant with this value");
        for (Site s : l) if (s.unsure) throw refuse(t, "the line may have another constant with this value");
        if (same.size() > 1) {
            // which is which? It does not matter if all become the same.
            boolean equal = true;
            for (Tok x : same) equal &= to.get(x).key().equals(n.key());
            if (!equal) {
                for (Site s : l) if (s.m != l.get(0).m) throw refuse(t, "several literals with this value on the line");
                for (Tok x : same) if (src.reordered(x)) throw refuse(t, "several literals with this value on the line");
                // the pieces of a template come after everything that is evaluated for it
                for (Site s : l) if ((s.piece >= 0 || l.get(0).piece >= 0) && s.at != l.get(0).at) throw refuse(t, "several literals with this value on the line");
            }
        }
        c.site = l.get(same.indexOf(t));
        check(c, src.s);
        return c;
    }

    /** Would the compiler have made the same code with the other value? */
    private static void check(Change c, String text) throws Refused {
        Site s = c.site;
        for (Use u : s.uses) if (u.by instanceof VarInsnNode && u.by.getOpcode() >= Opcodes.ISTORE) stored(c, s.flow.local((VarInsnNode) u.by), text);
        Object v0 = c.to.val;
        if (c.from.kind == 'I') { // 1 as a Long is one instruction, 7 as a Long can be two
            long n = Math.abs((Long) v0);
            boolean shortest = c.wide && (s.at.getOpcode() == Opcodes.LCONST_0 || s.at.getOpcode() == Opcodes.LCONST_1) && n > 1;
            for (Use u : s.uses) {
                int o = u.by.getOpcode();
                shortest |= (o == Opcodes.I2L || o == Opcodes.I2F || o == Opcodes.I2D) && n <= 2;
            }
            if (shortest) throw refuse(c.from, "a converted number is compiled differently");
        }
        if (s.m.name.startsWith("<") && (v0 instanceof Number ? ((Number) v0).doubleValue() == 0 : v0.equals(false) || v0.equals("\0"))) {
            for (Use u : s.uses) if (u.by.getOpcode() == Opcodes.PUTFIELD || u.by.getOpcode() == Opcodes.PUTSTATIC) throw refuse(c.from, "a property does not have to be set to a default value");
        }
        if (c.from.kind == 'S') {
            String v = (String) c.to.val, old = (String) c.from.val;
            if (s.piece >= 0) {
                if (v.isEmpty()) throw refuse(c.from, "an empty part of a string is not in the code");
                if (v.indexOf('\u0001') >= 0 || v.indexOf('\u0002') >= 0) throw refuse(c.from, "a control character");
            }
            if (v.getBytes(StandardCharsets.UTF_8).length > 20000) throw refuse(c.from, "a very long string");
            if (s.character && v.length() != 1) throw refuse(c.from, "one character is compiled differently");
            for (Use u : s.uses) {
                if (!(u.by instanceof MethodInsnNode)) continue;
                MethodInsnNode call = (MethodInsnNode) u.by;
                if (call.owner.equals("java/lang/String") && call.name.equals("equals")) throw refuse(c.from, "a branch of a `when`");
                if (call.name.equals("append") && !s.character && (v.length() < 2 || old.isEmpty())) throw refuse(c.from, "a short string is compiled differently");
            }
            return;
        }
        for (Use u : s.uses) {
            Type t = s.flow.type(u);
            if (c.from.kind != 'I' || t == null) continue;
            long v = (Long) c.to.constant();
            if (t == Type.BYTE_TYPE && v != (byte) v || t == Type.SHORT_TYPE && v != (short) v) throw refuse(c.from, "the new value does not fit");
        }
    }

    /**
     * The compiler knows the value of a local variable that is set to a constant: it removes
     * branches that this value never takes, and does not initialize a `var` twice if the
     * value is the default one.
     */
    private static void stored(Change c, String name, String text) throws Refused {
        char kind = c.from.kind;
        if (kind == 'S') return;
        if (kind == 'Z') throw refuse(c.from, "a variable that may decide a branch");
        boolean zero = ((Number) c.from.constant()).doubleValue() == 0 != (((Number) c.to.constant()).doubleValue() == 0);
        if (name.startsWith("$this$")) return; // of an inlined property like .dp
        String word = "\\b" + java.util.regex.Pattern.quote(name) + "\\b";
        if (name.isEmpty() || zero && java.util.regex.Pattern.compile("\\bvar\\s+" + word).matcher(text).find()) throw refuse(c.from, "a variable that is set twice");
        if (kind != 'I') return;
        String before = "([=!<>]=|[<>]|\\.\\.|\\b(when|if|while|repeat)\\s*\\(|\\b(in|until|downTo|step))\\s*-?\\s*", after = "\\s*([=!<>]=|[<>]|\\.\\.|(in|until|downTo)\\b)";
        if (name.contains("$iv") || java.util.regex.Pattern.compile(before + word + "|" + word + after).matcher(text).find()) throw refuse(c.from, "a variable that may decide a branch");
    }

    private static void apply(Patch p, Change c) throws Refused {
        Site s = c.site;
        p.classes.add(s.cls);
        p.methods.add(s.m);
        Object v = c.to.constant();
        AbstractInsnNode n;
        if (s.piece >= 0) {
            String[] r = recipe(s.at);
            r[s.piece] = (String) v;
            ((InvokeDynamicInsnNode) s.at).bsmArgs[0] = String.join("\u0001", r);
            n = s.at;
        } else {
            char kind = c.wide ? 'J' : c.from.kind;
            if (kind == 'Z') {
                kind = 'I';
                v = (Boolean) v ? 1L : 0L;
            }
            if (s.character) {
                kind = 'I';
                v = (long) ((String) v).charAt(0);
            }
            n = push(kind, v);
            if (s.m.name.equals("<clinit>")) {
                Static x = initializer(s, kind, v);
                if (x == null) throw refuse(c.from, "a value that is computed once, when its class is loaded");
                p.statics.add(x);
            }
            s.m.instructions.set(s.at, n);
        }
        if (s.piece >= 0 && s.m.name.equals("<clinit>")) throw refuse(c.from, "a value that is computed once, when its class is loaded");
    }

    /** Finds the class files of what is called; null if there is none. */
    interface Lookup {
        byte[] find(String name);
    }

    /**
     * Follows a constant to the composables it is passed to. The Compose compiler tells them
     * that a constant argument never changes, so what they remember of it stays; their groups
     * have to be made again. false: it goes somewhere else.
     */
    private static boolean reach(Site s, Lookup lookup, Set<Integer> keys) {
        Set<AbstractInsnNode> seen = Collections.newSetFromMap(new IdentityHashMap<>());
        Deque<AbstractInsnNode> todo = new ArrayDeque<>();
        todo.add(s.at);
        while (!todo.isEmpty()) {
            AbstractInsnNode n = todo.poll();
            if (!seen.add(n)) continue;
            if (n instanceof VarInsnNode && n.getOpcode() >= Opcodes.ISTORE) {
                s.flow.loads.forEach((load, v) -> {
                    if (v.insns.contains(n)) todo.add(load);
                });
                continue;
            }
            for (Use u : users(s.flow, n)) {
                AbstractInsnNode by = u.by;
                int o = by.getOpcode();
                if (by instanceof MethodInsnNode) {
                    MethodInsnNode call = (MethodInsnNode) by;
                    if (call.desc.contains("L" + COMPOSER + ";")) {
                        if (call.owner.equals("androidx/compose/ui/ComposedModifierKt") && call.name.startsWith("materialize")) continue; // Updater.set follows
                        Integer k = restartKey(call, lookup);
                        if (k == null) return false;
                        keys.add(k);
                    } else if (call.owner.equals("androidx/compose/runtime/Updater")) {
                        continue; // compares values
                    } else if (call.owner.equals("kotlin/jvm/internal/Intrinsics")) {
                        if (Type.getReturnType(call.desc) != Type.VOID_TYPE) todo.add(by);
                    } else if (call.owner.startsWith("androidx/compose/runtime/") || call.name.equals("<init>")) {
                        return false; // kept in the slot table or in an object
                    } else if (Type.getReturnType(call.desc) == Type.VOID_TYPE) {
                        continue; // done again with the new value
                    } else {
                        todo.add(by);
                    }
                } else if (concat(by) || by instanceof VarInsnNode || o >= Opcodes.IADD && o <= Opcodes.DCMPG || o == Opcodes.CHECKCAST || o == Opcodes.DUP || o == Opcodes.DUP2) {
                    todo.add(by);
                } else if (!(by instanceof JumpInsnNode) && o != Opcodes.POP && o != Opcodes.TABLESWITCH && o != Opcodes.LOOKUPSWITCH) {
                    return false;
                }
            }
        }
        return true;
    }

    private static Integer restartKey(MethodInsnNode call, Lookup lookup) {
        byte[] b = lookup.find(call.owner);
        if (b == null) return null;
        for (MethodNode m : new Cls(call.owner, b).node.methods) {
            if (!m.name.equals(call.name) || !m.desc.equals(call.desc)) continue;
            for (AbstractInsnNode n = m.instructions.getFirst(); n != null; n = n.getNext()) {
                if (n instanceof MethodInsnNode && ((MethodInsnNode) n).name.equals("startRestartGroup")) return intBefore(n, 4);
            }
        }
        return null;
    }

    /** Is it between a look into the slot table and the store there: evaluated only once? */
    private static boolean remembered(AbstractInsnNode at) {
        for (AbstractInsnNode n = at.getNext(); n != null; n = n.getNext()) {
            if (!(n instanceof MethodInsnNode) || !((MethodInsnNode) n).owner.equals(COMPOSER)) continue;
            String name = ((MethodInsnNode) n).name;
            if (name.equals("updateRememberedValue")) return true;
            if (name.equals("rememberedValue")) return false;
        }
        return false;
    }

    /** The static field that a constant ends up in, through conversions and calls with one argument. */
    private static Static initializer(Site s, char kind, Object v) {
        Static x = new Static();
        x.kind = kind;
        x.value = v;
        AbstractInsnNode from = s.at;
        List<Use> uses = s.uses;
        for (int i = 0; i < 6 && uses.size() == 1; i++) {
            AbstractInsnNode by = uses.get(0).by;
            if (by.getOpcode() == Opcodes.PUTSTATIC) {
                FieldInsnNode p = (FieldInsnNode) by;
                x.owner = p.owner;
                x.field = p.name;
                x.desc = p.desc;
                return x;
            }
            if (by.getOpcode() == Opcodes.I2F && x.calls.isEmpty() && x.kind == 'I') {
                x.kind = 'F';
                x.value = (float) (Long) x.value;
            } else if (by.getOpcode() == Opcodes.INVOKESTATIC && Type.getArgumentTypes(((MethodInsnNode) by).desc).length == 1) {
                x.calls.add((MethodInsnNode) by);
            } else if (by instanceof VarInsnNode) {
                // "val Int.dp" is inlined: its receiver goes through a local variable
                AbstractInsnNode load = null;
                int loads = 0;
                for (AbstractInsnNode n : s.m.instructions) {
                    if (n instanceof VarInsnNode && n.getOpcode() < Opcodes.ISTORE && ((VarInsnNode) n).var == ((VarInsnNode) by).var
                            && s.flow.local((VarInsnNode) n).equals(s.flow.local((VarInsnNode) by)) && s.m.instructions.indexOf(n) > s.m.instructions.indexOf(by)) {
                        if (load == null) load = n;
                        loads++;
                    }
                }
                if (load == null || loads > 1 && !s.flow.local((VarInsnNode) by).contains("$this$")) return null;
                from = load;
                uses = users(s.flow, load);
                continue;
            } else {
                return null;
            }
            from = by;
            uses = users(s.flow, from);
        }
        return null;
    }

    /** Who takes the result of any instruction. */
    private static List<Use> users(Flow f, AbstractInsnNode n) {
        List<Use> out = new ArrayList<>();
        f.args.forEach((by, a) -> {
            for (int i = 0; i < a.length; i++) if (a[i].insns.contains(n)) out.add(new Use(by, i, a[i].insns.size() > 1));
        });
        return out;
    }

    // ---- which groups to run again -------------------------------------------------------

    /**
     * Keys of the Compose groups around the methods: the restart group of a composable, the
     * group of a composable lambda, or those of whoever calls it. null: cannot be told (called
     * from outside of all, through an interface…), everything has to be composed again.
     */
    static Set<Integer> groups(List<Cls> all, Set<MethodNode> changed) {
        Map<MethodNode, Cls> owner = new IdentityHashMap<>();
        for (Cls c : all) for (MethodNode m : c.node.methods) owner.put(m, c);
        Set<Integer> keys = new TreeSet<>();
        Set<MethodNode> seen = Collections.newSetFromMap(new IdentityHashMap<>());
        seen.addAll(changed);
        Deque<MethodNode> todo = new ArrayDeque<>(changed);
        while (!todo.isEmpty()) {
            MethodNode m = todo.poll();
            Cls c = owner.get(m);
            Integer key = null;
            for (AbstractInsnNode n = m.instructions.getFirst(); n != null && key == null; n = n.getNext()) {
                if (n instanceof MethodInsnNode && ((MethodInsnNode) n).name.equals("startRestartGroup")) key = intBefore(n, 4);
            }
            if (key != null) {
                keys.add(key);
                continue;
            }
            boolean hidden = (m.access & (Opcodes.ACC_PRIVATE | Opcodes.ACC_STATIC)) != 0 || m.name.equals("<init>");
            boolean lambda = "kotlin/jvm/internal/Lambda".equals(c.node.superName);
            if (!hidden && !lambda && (!c.node.interfaces.isEmpty() || !"java/lang/Object".equals(c.node.superName))) return null;
            boolean found = false;
            for (Cls o : all) {
                for (MethodNode x : o.node.methods) {
                    for (AbstractInsnNode n = x.instructions.getFirst(); n != null; n = n.getNext()) {
                        boolean calls = false, made = false;
                        if (n instanceof MethodInsnNode) {
                            MethodInsnNode i = (MethodInsnNode) n;
                            calls = i.owner.equals(c.node.name) && i.name.equals(m.name) && i.desc.equals(m.desc);
                        } else if (n instanceof InvokeDynamicInsnNode) {
                            for (Object arg : ((InvokeDynamicInsnNode) n).bsmArgs) {
                                if (arg instanceof Handle) {
                                    Handle h = (Handle) arg;
                                    made |= h.getOwner().equals(c.node.name) && h.getName().equals(m.name) && h.getDesc().equals(m.desc);
                                }
                            }
                        } else if (lambda && x != m && o != c) {
                            made = n.getOpcode() == Opcodes.NEW && ((TypeInsnNode) n).desc.equals(c.node.name)
                                    || n.getOpcode() == Opcodes.GETSTATIC && ((FieldInsnNode) n).owner.equals(c.node.name);
                        }
                        if (!calls && !made) continue;
                        found = true;
                        Integer k = made ? lambdaKey(n) : null;
                        if (k != null) keys.add(k);
                        else if (seen.add(x)) todo.add(x);
                    }
                }
            }
            // a static method that nobody calls (the getter of a field) shows nothing
            if (!found && ((m.access & Opcodes.ACC_STATIC) == 0 || (m.access & Opcodes.ACC_SYNTHETIC) != 0)) return null;
        }
        return keys.size() > 40 ? null : keys;
    }

    private static boolean stable(MethodNode m, ClassNode c) {
        List<org.jetbrains.org.objectweb.asm.tree.AnnotationNode> l = new ArrayList<>();
        for (List<org.jetbrains.org.objectweb.asm.tree.AnnotationNode> x : Arrays.asList(m.visibleAnnotations, m.invisibleAnnotations, c.visibleAnnotations, c.invisibleAnnotations)) if (x != null) l.addAll(x);
        for (org.jetbrains.org.objectweb.asm.tree.AnnotationNode a : l) if (a.desc.equals("Landroidx/compose/runtime/Stable;") || a.desc.equals("Landroidx/compose/runtime/Immutable;")) return true;
        return false;
    }

    /**
     * Are these functions called only in the bodies of composables, directly or by functions
     * of the same kind? Then running all composables again shows their new results: Compose
     * does not know that they are constant, and compares them.
     */
    static boolean called(List<Cls> all, Set<MethodNode> changed) {
        Map<MethodNode, Cls> owner = new IdentityHashMap<>();
        for (Cls c : all) for (MethodNode m : c.node.methods) owner.put(m, c);
        Set<MethodNode> seen = Collections.newSetFromMap(new IdentityHashMap<>());
        seen.addAll(changed);
        Deque<MethodNode> todo = new ArrayDeque<>(changed);
        while (!todo.isEmpty()) {
            MethodNode m = todo.poll();
            Cls c = owner.get(m);
            if ((m.access & Opcodes.ACC_STATIC) == 0 || (m.access & Opcodes.ACC_SYNTHETIC) != 0 || m.name.startsWith("<") || stable(m, c.node)) return false;
            boolean found = false;
            for (Cls o : all) {
                for (MethodNode x : o.node.methods) {
                    for (AbstractInsnNode n = x.instructions.getFirst(); n != null; n = n.getNext()) {
                        if (n instanceof InvokeDynamicInsnNode) {
                            for (Object arg : ((InvokeDynamicInsnNode) n).bsmArgs) {
                                if (arg instanceof Handle && ((Handle) arg).getOwner().equals(c.node.name) && ((Handle) arg).getName().equals(m.name)) return false;
                            }
                        }
                        if (!(n instanceof MethodInsnNode)) continue;
                        MethodInsnNode i = (MethodInsnNode) n;
                        if (!i.owner.equals(c.node.name) || !i.name.equals(m.name) || !i.desc.equals(m.desc)) continue;
                        found = true;
                        if (composable(x)) {
                            if (remembered(n)) return false;
                        } else if (seen.add(x)) {
                            todo.add(x);
                        }
                    }
                }
            }
            if (!found) return false;
        }
        return true;
    }

    /**
     * Is a field with a new value only read in the bodies of composables, directly or through
     * its getter? Then this works like a changed constant there; keys as in Patch.callees.
     */
    static boolean read(List<Cls> all, Static x, Lookup lookup, Set<Integer> keys) {
        Set<String> getters = new HashSet<>();
        for (Cls c : all) {
            for (MethodNode m : c.node.methods) {
                if (!c.node.name.equals(x.owner) || (m.access & Opcodes.ACC_STATIC) == 0 || !m.desc.equals("()" + x.desc)) continue;
                List<AbstractInsnNode> l = code(m, new IdentityHashMap<>());
                if (l.size() == 2 && l.get(0) instanceof FieldInsnNode && ((FieldInsnNode) l.get(0)).name.equals(x.field)) getters.add(m.name);
            }
        }
        for (Cls c : all) {
            for (MethodNode m : c.node.methods) {
                if (m.name.equals("<clinit>") || c.node.name.equals(x.owner) && getters.contains(m.name)) continue;
                Flow flow = null;
                for (AbstractInsnNode n = m.instructions.getFirst(); n != null; n = n.getNext()) {
                    boolean reads = n.getOpcode() == Opcodes.GETSTATIC && ((FieldInsnNode) n).owner.equals(x.owner) && ((FieldInsnNode) n).name.equals(x.field)
                            || n instanceof MethodInsnNode && ((MethodInsnNode) n).owner.equals(x.owner) && getters.contains(((MethodInsnNode) n).name) && ((MethodInsnNode) n).desc.equals("()" + x.desc);
                    if (!reads) continue;
                    if (!composable(m) || remembered(n)) return false;
                    Site s = new Site();
                    s.at = n;
                    try {
                        if (flow == null) flow = new Flow(c.node.name, m);
                    } catch (Refused e) {
                        return false;
                    }
                    s.flow = flow;
                    if (!reach(s, lookup, keys)) return false;
                }
            }
        }
        return true;
    }

    /** The key of the composable lambda that is being made of the function object at n. */
    private static Integer lambdaKey(AbstractInsnNode n) {
        int i = 0;
        for (AbstractInsnNode f = n.getNext(); f != null && i < 12; f = f.getNext()) {
            if (f.getOpcode() < 0) continue;
            i++;
            if (f instanceof InvokeDynamicInsnNode) return null;
            if (f instanceof MethodInsnNode) {
                String name = ((MethodInsnNode) f).name;
                if (name.startsWith("composableLambda") || name.startsWith("rememberComposableLambda")) return intBefore(n, 6);
            }
        }
        return null;
    }

    private static Integer intBefore(AbstractInsnNode n, int max) {
        int i = 0;
        for (AbstractInsnNode p = n.getPrevious(); p != null && i < max; p = p.getPrevious()) {
            if (p.getOpcode() < 0) continue;
            i++;
            if (p instanceof LdcInsnNode && ((LdcInsnNode) p).cst instanceof Integer) return (Integer) ((LdcInsnNode) p).cst;
        }
        return null;
    }

    /** The methods that use a static field whose value was computed when its class was loaded. */
    static Set<MethodNode> readers(List<Cls> all, Static x) throws Refused {
        Set<MethodNode> out = Collections.newSetFromMap(new IdentityHashMap<>());
        for (Cls c : all) {
            for (MethodNode m : c.node.methods) {
                for (AbstractInsnNode n = m.instructions.getFirst(); n != null; n = n.getNext()) {
                    if (n.getOpcode() == Opcodes.GETSTATIC && ((FieldInsnNode) n).owner.equals(x.owner) && ((FieldInsnNode) n).name.equals(x.field)) out.add(m);
                }
            }
        }
        // through the getter as well
        for (Cls c : all) {
            for (MethodNode m : c.node.methods) {
                if (!m.name.equals("<clinit>")) continue;
                boolean reads = out.contains(m);
                for (AbstractInsnNode n = m.instructions.getFirst(); n != null && !reads; n = n.getNext()) {
                    if (!(n instanceof MethodInsnNode) || !((MethodInsnNode) n).owner.equals(x.owner)) continue;
                    for (MethodNode g : out) reads |= g.name.equals(((MethodInsnNode) n).name) && g.desc.equals(((MethodInsnNode) n).desc);
                }
                if (reads) throw new Refused("other values were computed from " + x.field + " when their class was loaded");
            }
        }
        return out;
    }

    // ---- comparison ----------------------------------------------------------------------

    /** The difference between what runs and what was compiled. */
    static final class Diff {
        /** Something else than the methods' code: null if equal. */
        String shape;
        /** Methods of the running class whose code differs. */
        final Set<MethodNode> methods = Collections.newSetFromMap(new IdentityHashMap<>());
        final List<String> names = new ArrayList<>();
        boolean initializer; // a value that was computed when the class was loaded
        boolean lines; // the code is on other lines

        boolean same() {
            return shape == null && names.isEmpty();
        }
    }

    // they describe source positions, and nothing at run time reads them
    private static final Set<String> POSITION_ANNOTATIONS = Set.of("Landroidx/compose/runtime/internal/FunctionKeyMeta;",
            "Landroidx/compose/runtime/internal/FunctionKeyMeta$Container;", "Landroidx/compose/runtime/internal/FunctionKeyMetaClass;",
            "Lkotlin/jvm/internal/SourceDebugExtension;", "Lkotlin/coroutines/jvm/internal/DebugMetadata;");

    private static String annotations(List<? extends org.jetbrains.org.objectweb.asm.tree.AnnotationNode> l) {
        if (l == null) return "";
        TreeSet<String> out = new TreeSet<>();
        for (org.jetbrains.org.objectweb.asm.tree.AnnotationNode a : l) if (!POSITION_ANNOTATIONS.contains(a.desc)) out.add(a.desc + values(a.values));
        return out.toString();
    }

    private static String values(Object v) {
        if (v == null) return "";
        if (v instanceof org.jetbrains.org.objectweb.asm.tree.AnnotationNode) {
            org.jetbrains.org.objectweb.asm.tree.AnnotationNode a = (org.jetbrains.org.objectweb.asm.tree.AnnotationNode) v;
            return a.desc + values(a.values);
        }
        StringBuilder b = new StringBuilder();
        if (v instanceof List) {
            for (Object x : (List<?>) v) b.append(values(x)).append(';');
        } else if (v.getClass().isArray()) {
            for (int i = 0; i < java.lang.reflect.Array.getLength(v); i++) b.append(values(java.lang.reflect.Array.get(v, i))).append(',');
        } else {
            return v.toString();
        }
        return b.toString();
    }

    /**
     * Compares the class that runs with the compiled one and makes the compiled one continue
     * it: methods with the same code keep the group keys that the running composition knows.
     */
    static Diff merge(Cls live, Cls real) throws Refused {
        Diff d = new Diff();
        ClassNode a = live.node, b = real.node;
        if (a.access != b.access || !Objects.equals(a.superName, b.superName) || !a.interfaces.equals(b.interfaces)) d.shape = "class";
        else if (!annotations(a.visibleAnnotations).equals(annotations(b.visibleAnnotations))) d.shape = "annotations";
        TreeMap<String, String> fa = new TreeMap<>(), fb = new TreeMap<>();
        a.fields.forEach(f -> fa.put(f.name + f.desc, f.access + " " + f.value + annotations(f.visibleAnnotations)));
        b.fields.forEach(f -> fb.put(f.name + f.desc, f.access + " " + f.value + annotations(f.visibleAnnotations)));
        if (d.shape == null && !fa.equals(fb)) d.shape = "fields";
        Map<String, MethodNode> old = new HashMap<>();
        for (MethodNode m : a.methods) old.put(m.name + m.desc, m);
        for (MethodNode m : b.methods) {
            MethodNode o = old.remove(m.name + m.desc);
            if (o == null || o.access != m.access) {
                d.shape = "methods";
                continue;
            }
            if (!same(b.name, o, m)) {
                d.names.add(m.name + m.desc);
                d.methods.add(o);
                if (m.name.equals("<clinit>")) d.initializer = true;
            }
        }
        if (!old.isEmpty()) d.shape = "methods";
        d.lines = !lines(a).equals(lines(b));
        return d;
    }

    private static List<Integer> lines(ClassNode c) {
        List<Integer> out = new ArrayList<>();
        for (MethodNode m : c.methods) {
            for (AbstractInsnNode n = m.instructions.getFirst(); n != null; n = n.getNext()) {
                if (n instanceof LineNumberNode) out.add(((LineNumberNode) n).line);
            }
        }
        return out;
    }

    /** The text with one literal changed, for each of the simple ones. */
    static List<String> variants(String text) {
        List<String> out = new ArrayList<>();
        try {
            for (Tok t : new Source(text).toks) {
                String to = t.kind == 'S' ? "x" : t.kind == 'I' ? "1" : null;
                if (to != null) out.add(text.substring(0, t.end) + to + text.substring(t.end));
            }
        } catch (Refused e) {
            // none
        }
        return out;
    }

    private static List<AbstractInsnNode> code(MethodNode m, Map<LabelNode, Integer> labels) {
        List<AbstractInsnNode> out = new ArrayList<>(m.instructions.size());
        for (AbstractInsnNode n = m.instructions.getFirst(); n != null; n = n.getNext()) {
            if (n instanceof LabelNode) labels.put((LabelNode) n, out.size());
            else if (n.getOpcode() >= 0) out.add(n);
        }
        return out;
    }

    /** If the code is the same, m gets the source positions that o has in its constants. */
    private static boolean same(String owner, MethodNode o, MethodNode m) throws Refused {
        if (!annotations(o.visibleAnnotations).equals(annotations(m.visibleAnnotations))) return false;
        Map<LabelNode, Integer> lo = new IdentityHashMap<>(), lm = new IdentityHashMap<>();
        List<AbstractInsnNode> a = code(o, lo), b = code(m, lm);
        if (a.size() != b.size() || o.tryCatchBlocks.size() != m.tryCatchBlocks.size()) return false;
        for (int i = 0; i < o.tryCatchBlocks.size(); i++) {
            TryCatchBlockNode x = o.tryCatchBlocks.get(i), y = m.tryCatchBlocks.get(i);
            if (!lo.get(x.start).equals(lm.get(y.start)) || !lo.get(x.end).equals(lm.get(y.end)) || !lo.get(x.handler).equals(lm.get(y.handler)) || !Objects.equals(x.type, y.type)) return false;
        }
        Map<AbstractInsnNode, AbstractInsnNode> moved = new IdentityHashMap<>();
        for (int i = 0; i < a.size(); i++) {
            AbstractInsnNode x = a.get(i), y = b.get(i);
            Object[] c = constant(x), k = constant(y);
            if (c != null && k != null) {
                if (c[0].equals(k[0]) && c[1].equals(k[1])) continue;
                if (!c[0].equals(k[0])) return false;
                moved.put(y, x);
            } else if (!same(x, y, lo, lm)) {
                return false;
            }
        }
        if (moved.isEmpty()) return true;
        Flow f = new Flow(owner, m);
        for (AbstractInsnNode y : moved.keySet()) {
            List<Use> uses = f.uses.getOrDefault(y, List.of());
            if (uses.isEmpty()) return false;
            for (Use u : uses) if (origin(f, u, constant(y)) != POSITION) return false;
        }
        moved.forEach((y, x) -> {
            Object[] c = constant(x);
            m.instructions.set(y, push((char) c[0], c[1]));
        });
        return true;
    }

    private static boolean same(AbstractInsnNode x, AbstractInsnNode y, Map<LabelNode, Integer> lx, Map<LabelNode, Integer> ly) {
        if (x.getOpcode() != y.getOpcode()) return false;
        if (x instanceof VarInsnNode) return ((VarInsnNode) x).var == ((VarInsnNode) y).var;
        if (x instanceof IntInsnNode) return ((IntInsnNode) x).operand == ((IntInsnNode) y).operand;
        if (x instanceof TypeInsnNode) return ((TypeInsnNode) x).desc.equals(((TypeInsnNode) y).desc);
        if (x instanceof LdcInsnNode) return ((LdcInsnNode) x).cst.equals(((LdcInsnNode) y).cst);
        if (x instanceof IincInsnNode) return ((IincInsnNode) x).var == ((IincInsnNode) y).var && ((IincInsnNode) x).incr == ((IincInsnNode) y).incr;
        if (x instanceof JumpInsnNode) return lx.get(((JumpInsnNode) x).label).equals(ly.get(((JumpInsnNode) y).label));
        if (x instanceof FieldInsnNode) {
            FieldInsnNode a = (FieldInsnNode) x, b = (FieldInsnNode) y;
            return a.owner.equals(b.owner) && a.name.equals(b.name) && a.desc.equals(b.desc);
        }
        if (x instanceof MethodInsnNode) {
            MethodInsnNode a = (MethodInsnNode) x, b = (MethodInsnNode) y;
            return a.owner.equals(b.owner) && a.name.equals(b.name) && a.desc.equals(b.desc);
        }
        if (x instanceof InvokeDynamicInsnNode) {
            InvokeDynamicInsnNode a = (InvokeDynamicInsnNode) x, b = (InvokeDynamicInsnNode) y;
            return a.name.equals(b.name) && a.desc.equals(b.desc) && a.bsm.equals(b.bsm) && Arrays.equals(a.bsmArgs, b.bsmArgs);
        }
        if (x instanceof MultiANewArrayInsnNode) return ((MultiANewArrayInsnNode) x).desc.equals(((MultiANewArrayInsnNode) y).desc) && ((MultiANewArrayInsnNode) x).dims == ((MultiANewArrayInsnNode) y).dims;
        if (x instanceof TableSwitchInsnNode) {
            TableSwitchInsnNode a = (TableSwitchInsnNode) x, b = (TableSwitchInsnNode) y;
            return a.min == b.min && a.max == b.max && targets(a.dflt, a.labels, lx).equals(targets(b.dflt, b.labels, ly));
        }
        if (x instanceof LookupSwitchInsnNode) {
            LookupSwitchInsnNode a = (LookupSwitchInsnNode) x, b = (LookupSwitchInsnNode) y;
            return a.keys.equals(b.keys) && targets(a.dflt, a.labels, lx).equals(targets(b.dflt, b.labels, ly));
        }
        return true;
    }

    private static List<Integer> targets(LabelNode other, List<LabelNode> l, Map<LabelNode, Integer> at) {
        List<Integer> out = new ArrayList<>();
        out.add(at.get(other));
        for (LabelNode x : l) out.add(at.get(x));
        return out;
    }
}
