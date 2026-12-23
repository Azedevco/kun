package lsp

import (
	"regexp"
	"strings"
)

var (
	rePre            = regexp.MustCompile(`(?is)<pre[^>]*>(.*?)</pre>`)
	reInlineCode     = regexp.MustCompile(`(?s)\{@(code|literal)\s+((?:[^{}]|\{[^{}]*\})*)\}`)
	reInlineLink     = regexp.MustCompile(`(?s)\{@(?:link|linkplain)\s+([^\s{}]+)(?:\s+([^{}]*))?\}`)
	reInlineOtherTag = regexp.MustCompile(`(?s)\{@(?:value|inheritDoc|docRoot)(?:\s+[^{}]*)?\}`)
	reAnchor         = regexp.MustCompile(`(?is)<a\s+[^>]*?href\s*=\s*["']([^"']*)["'][^>]*>(.*?)</a>`)
	reHeading        = regexp.MustCompile(`(?is)<h[1-6][^>]*>(.*?)</h[1-6]>`)
	reParagraph      = regexp.MustCompile(`(?i)</?p(?:\s[^>]*)?/?>`)
	reBreak          = regexp.MustCompile(`(?i)<br\s*/?>`)
	reListItem       = regexp.MustCompile(`(?i)<li(?:\s[^>]*)?>`)
	reListBlock      = regexp.MustCompile(`(?i)</?(?:ul|ol|dl|li|dd)(?:\s[^>]*)?/?>`)
	reBold           = regexp.MustCompile(`(?i)</?(?:b|strong)>`)
	reItalic         = regexp.MustCompile(`(?i)</?(?:i|em)>`)
	reCodeTag        = regexp.MustCompile(`(?i)</?(?:code|tt)>`)
	reOtherHTML      = regexp.MustCompile(`(?i)</?(?:div|span|table|thead|tbody|tfoot|tr|td|th|caption|blockquote|dt|hr|font|small|big|sup|sub|center|u|a|pre|body|html)(?:\s[^>]*)?/?>`)
	reBlankRuns      = regexp.MustCompile(`\n{3,}`)
	reLabelLink      = regexp.MustCompile(`\[([^\[\]\n]+)\]\[([^\[\]\n]+)\]`)
	reNameLink       = regexp.MustCompile(`\[([A-Za-z_][\w.]*(?:\(\))?)\]`)
	reSimpleRef      = regexp.MustCompile(`^[\w.#$()<>,\[\]]+$`)
)

var htmlEntities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&apos;", "'",
	"&nbsp;", " ", "&amp;", "&", "&#64;", "@", "&#42;", "*", "&#x2F;", "/")

// javadocRef turns a Javadoc reference (pkg.Class#member(Type)) into Kotlin style (Class.member).
func javadocRef(ref string) string {
	ref = strings.TrimSpace(ref)
	ref = strings.TrimPrefix(ref, "#")
	if i := strings.IndexByte(ref, '('); i >= 0 {
		ref = ref[:i]
	}
	return strings.ReplaceAll(ref, "#", ".")
}

// mapOutsideCode applies fn to the parts of text that are not fenced or inline code.
func mapOutsideCode(text string, fn func(string) string) string {
	var out strings.Builder
	rest := text
	for len(rest) > 0 {
		i := strings.Index(rest, "```")
		if i < 0 {
			out.WriteString(mapInline(rest, fn))
			break
		}
		out.WriteString(mapInline(rest[:i], fn))
		rest = rest[i:]
		end := strings.Index(rest[3:], "```")
		if end < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:3+end+3])
		rest = rest[3+end+3:]
	}
	return out.String()
}

// mapInline applies fn to text outside single-line `code` spans.
func mapInline(text string, fn func(string) string) string {
	var out strings.Builder
	for len(text) > 0 {
		i := strings.IndexByte(text, '`')
		if i < 0 {
			out.WriteString(fn(text))
			break
		}
		j := strings.IndexByte(text[i+1:], '`')
		if nl := strings.IndexByte(text[i+1:], '\n'); j < 0 || nl >= 0 && nl < j {
			out.WriteString(fn(text[:i+1]))
			text = text[i+1:]
			continue
		}
		out.WriteString(fn(text[:i]))
		out.WriteString(text[i : i+j+2])
		text = text[i+j+2:]
	}
	return out.String()
}

func javadocPre(m string) string {
	inner := rePre.FindStringSubmatch(m)[1]
	inner = reCodeTag.ReplaceAllString(inner, "")
	inner = strings.Trim(inner, "\n")
	if t := strings.TrimSpace(inner); strings.HasPrefix(t, "{@code") && strings.HasSuffix(t, "}") {
		inner = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(t, "{@code"), "}"))
	}
	inner = reInlineLink.ReplaceAllStringFunc(inner, func(s string) string {
		g := reInlineLink.FindStringSubmatch(s)
		if strings.TrimSpace(g[2]) != "" {
			return strings.TrimSpace(g[2])
		}
		return javadocRef(g[1])
	})
	inner = htmlEntities.Replace(inner)
	return "\n\n```\n" + strings.Trim(inner, "\n") + "\n```\n\n"
}

// htmlInline converts Javadoc inline tags and HTML in prose.
func htmlInline(s string) string {
	s = reInlineCode.ReplaceAllStringFunc(s, func(m string) string {
		g := reInlineCode.FindStringSubmatch(m)
		body := strings.TrimSpace(g[2])
		if g[1] == "literal" || strings.Contains(body, "`") {
			return body
		}
		return "`" + strings.Join(strings.Fields(body), " ") + "`"
	})
	s = reInlineLink.ReplaceAllStringFunc(s, func(m string) string {
		g := reInlineLink.FindStringSubmatch(m)
		label := strings.TrimSpace(g[2])
		if label == "" {
			label = javadocRef(g[1])
		}
		return "`" + label + "`"
	})
	s = reInlineOtherTag.ReplaceAllString(s, "")
	s = reAnchor.ReplaceAllStringFunc(s, func(m string) string {
		g := reAnchor.FindStringSubmatch(m)
		text := strings.TrimSpace(reOtherHTML.ReplaceAllString(g[2], ""))
		if text == "" || strings.HasPrefix(g[1], "#") || !strings.Contains(g[1], "://") {
			return text
		}
		return "[" + text + "](" + g[1] + ")"
	})
	s = reHeading.ReplaceAllString(s, "\n\n**$1**\n\n")
	s = reParagraph.ReplaceAllString(s, "\n\n")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reListItem.ReplaceAllString(s, "\n- ")
	s = reListBlock.ReplaceAllString(s, "\n")
	s = reBold.ReplaceAllString(s, "**")
	s = reItalic.ReplaceAllString(s, "*")
	s = reCodeTag.ReplaceAllString(s, "`")
	s = reOtherHTML.ReplaceAllString(s, "")
	return htmlEntities.Replace(s)
}

// linkify renders KDoc [Name] and [label][Name] references as code.
func linkify(s string) string {
	s = reLabelLink.ReplaceAllStringFunc(s, func(m string) string {
		g := reLabelLink.FindStringSubmatch(m)
		if strings.ContainsAny(g[1], " \t") {
			return g[1]
		}
		return "`" + strings.Trim(g[1], "`") + "`"
	})
	var out strings.Builder
	last := 0
	for _, loc := range reNameLink.FindAllStringSubmatchIndex(s, -1) {
		end := loc[1]
		lineStart := loc[0] == 0 || s[loc[0]-1] == '\n'
		if end < len(s) && (s[end] == '(' || s[end] == '[' || s[end] == ':' && lineStart) {
			continue // markdown link, definition or reference label
		}
		out.WriteString(s[last:loc[0]])
		out.WriteString("`" + s[loc[2]:loc[3]] + "`")
		last = end
	}
	out.WriteString(s[last:])
	return out.String()
}

type docTag struct{ name, text string }

// kdocToMarkdown converts KDoc/Javadoc into markdown: [Name] links and {@code}/{@link}
// become code, HTML is converted or stripped, and block tags are rendered as sections.
func kdocToMarkdown(doc string) string {
	doc = rePre.ReplaceAllStringFunc(doc, javadocPre)
	doc = mapOutsideCode(doc, htmlInline)

	var body []string
	var tags []docTag
	fence := false
	for _, line := range strings.Split(doc, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			fence = !fence
		}
		if !fence && strings.HasPrefix(trim, "@") && len(trim) > 1 && trim[1] >= 'a' && trim[1] <= 'z' {
			name, rest, _ := strings.Cut(trim[1:], " ")
			tags = append(tags, docTag{name, strings.TrimSpace(rest)})
			continue
		}
		if len(tags) > 0 && !fence {
			if trim != "" {
				t := &tags[len(tags)-1]
				t.text = strings.TrimSpace(t.text + " " + trim)
			}
			continue
		}
		body = append(body, strings.TrimRight(line, " \t"))
	}

	var out []string
	if b := strings.TrimSpace(strings.Join(body, "\n")); b != "" {
		out = append(out, b)
	}
	section := func(s string) { out = append(out, s) }
	for _, t := range tags {
		if t.name == "deprecated" {
			section("**Deprecated:** " + t.text)
		}
	}
	var params []string
	for _, t := range tags {
		if t.name == "param" || t.name == "property" {
			name, desc, _ := strings.Cut(t.text, " ")
			name = strings.Trim(name, "[]`")
			item := "- `" + name + "`"
			if desc = strings.TrimSpace(desc); desc != "" {
				item += " — " + desc
			}
			params = append(params, item)
		}
	}
	if len(params) > 0 {
		section("**Parameters:**\n" + strings.Join(params, "\n"))
	}
	for _, t := range tags {
		switch t.name {
		case "return", "returns":
			section("**Returns:** " + t.text)
		case "receiver":
			section("**Receiver:** " + t.text)
		case "throws", "exception":
			name, desc, _ := strings.Cut(t.text, " ")
			section("**Throws:** `" + strings.Trim(name, "[]`") + "` " + strings.TrimSpace(desc))
		case "see":
			ref := t.text
			if ref != "" && !strings.ContainsAny(ref, " `[") && reSimpleRef.MatchString(ref) {
				ref = "`" + javadocRef(ref) + "`"
			}
			section("**See also:** " + ref)
		case "sample":
			section("**Sample:** `" + strings.Trim(t.text, "[]`") + "`")
		case "since":
			section("**Since:** " + t.text)
		case "author":
			section("**Author:** " + t.text)
		case "param", "property", "deprecated", "suppress", "constructor", "hide", "hidden":
		default:
			section("**@" + t.name + "** " + t.text)
		}
	}
	res := strings.Join(out, "\n\n")
	res = mapOutsideCode(res, linkify)
	res = reBlankRuns.ReplaceAllString(res, "\n\n")
	return strings.TrimSpace(res)
}
