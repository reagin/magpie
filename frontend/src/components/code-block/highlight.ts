// highlight splits a short example into pieces to colour: the language's
// own words, strings (an unquoted URL among them), names (numbers,
// constants, a shell's variables and flags) and comments. It reads the
// few languages the examples are written in, not a whole grammar.

export type CodeLang = "shell" | "python" | "js";
export type Tone = "keyword" | "string" | "name" | "comment";
export type Piece = { text: string; tone?: Tone };

const keywords: Record<CodeLang, Set<string>> = {
  shell: new Set(["export", "curl", "if", "then", "else", "fi", "for", "do", "done", "echo"]),
  python: new Set(["from", "import", "as", "def", "return", "if", "elif", "else", "for", "in", "while", "with", "class", "async", "await", "lambda", "not", "and", "or", "is"]),
  js: new Set(["import", "from", "export", "default", "const", "let", "var", "new", "await", "async", "function", "return", "if", "else", "for", "of", "in", "while", "typeof"]),
};
const constants = new Set(["True", "False", "None", "true", "false", "null", "undefined"]);

const comment: Record<CodeLang, string> = {
  shell: String.raw`(?<=^|\s)#[^\n]*`,
  python: String.raw`#[^\n]*`,
  js: String.raw`\/\/[^\n]*`,
};

// one pattern a language: comment | string or URL | number | word | flag
const patterns = Object.fromEntries(
  (Object.keys(comment) as CodeLang[]).map((lang) => [
    lang,
    new RegExp(
      [
        `(${comment[lang]})`,
        String.raw`("(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\])*'|\x60(?:\\.|[^\x60\\])*\x60|https?:\/\/[^\s"'\\]+)`,
        String.raw`(\b\d+(?:\.\d+)?\b)`,
        String.raw`([A-Za-z_$][\w$]*)`,
        lang === "shell" ? String.raw`((?<=\s)--?[A-Za-z][\w-]*)` : "(?!)",
      ].join("|"),
      "gm",
    ),
  ]),
) as Record<CodeLang, RegExp>;

function toneOf(lang: CodeLang, [, c, s, n, w, f]: RegExpExecArray): Tone | undefined {
  if (c) return "comment";
  if (s) return "string";
  if (n || f) return "name";
  if (keywords[lang].has(w)) return "keyword";
  if (constants.has(w) || (lang === "shell" && /^[A-Z][A-Z0-9_]+$/.test(w))) return "name";
  return undefined;
}

export function highlight(code: string, lang: CodeLang): Piece[] {
  const out: Piece[] = [];
  const push = (text: string, tone?: Tone) => {
    const last = out.at(-1);
    if (last && !last.tone && !tone) last.text += text;
    else out.push({ text, tone });
  };
  let at = 0;
  for (const m of code.matchAll(patterns[lang])) {
    if (m.index > at) push(code.slice(at, m.index));
    push(m[0], toneOf(lang, m));
    at = m.index + m[0].length;
  }
  if (at < code.length) push(code.slice(at));
  return out;
}
