// How a client connects to the gateway, in each API it speaks: the base
// URL it takes, the variables an SDK reads, and a first request in curl,
// Python and Node.js, laid out as the vendors' own docs lay theirs out.
// Images and videos name no model: the gateway makes them with the one
// picked in the MCP page's built-in tools (media). System One asks a
// decision model, not a chat model, and no SDK speaks it.
// The shell and curl examples are written for the shell picked: a POSIX
// one (bash, zsh) or PowerShell, whose plain curl is Invoke-WebRequest, so
// it calls curl.exe and hands it the body on stdin.

export type Lang = "shell" | "curl" | "python" | "node";
export type Shell = "unix" | "windows";
// the models a flavor's examples take
export type Pick = "chat" | "decide" | "media";

type Json = string | number | boolean | null | Json[] | { [key: string]: Json };
type Call = { path: string; headers: string[]; body: Json };

export type Flavor = {
  name: string;
  note: string;
  pick: Pick;
  // the built-in tool whose model a request naming none is made with
  media?: string;
  base: (url: string) => string;
  baseEnv?: string;
  keyEnv?: string;
  // the header a request carries the key in
  keyHeader: string;
  call: (m: string, k: string) => Call;
  python: (b: string, m: string, k: string) => string;
  node: (b: string, m: string, k: string) => string;
};

// a string as Python and JavaScript write it
const q = (s: string) => JSON.stringify(s);
const bearer = (k: string) => `Authorization: Bearer ${k}`;

const openaiClient = {
  python: (b: string, k: string) => `from openai import OpenAI

client = OpenAI(
    base_url=${q(b)},
    api_key=${q(k)},
)`,
  node: (b: string, k: string) => `import OpenAI from "openai";

const client = new OpenAI({
  baseURL: ${q(b)},
  apiKey: ${q(k)},
});`,
};

const decision = {
  state: { message: "My order never arrived, refund it" },
  questions: {
    team: {
      type: "choice",
      instructions: "Which team should answer the message?",
      criteria: { billing: "Payments and refunds", shipping: "Deliveries", other: "Anything else" },
    },
  },
};

export const flavors = {
  openai: {
    name: "OpenAI",
    note: "Chat Completions，多数工具使用的 API；能设置 OpenAI base URL 的工具都能接入",
    pick: "chat",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    keyHeader: "Authorization: Bearer",
    call: (m, k) => ({ path: "/chat/completions", headers: [bearer(k)], body: { model: m, messages: [{ role: "user", content: "hi" }] } }),
    python: (b, m, k) => `${openaiClient.python(b, k)}
r = client.chat.completions.create(
    model=${q(m)},
    messages=[{"role": "user", "content": "hi"}],
)
print(r.choices[0].message.content)`,
    node: (b, m, k) => `${openaiClient.node(b, k)}
const r = await client.chat.completions.create({
  model: ${q(m)},
  messages: [{ role: "user", content: "hi" }],
});
console.log(r.choices[0].message.content);`,
  },
  responses: {
    name: "Responses",
    note: "OpenAI 较新的 API：推理、内置工具项、加密推理；Codex 使用它",
    pick: "chat",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    keyHeader: "Authorization: Bearer",
    call: (m, k) => ({ path: "/responses", headers: [bearer(k)], body: { model: m, input: "hi" } }),
    python: (b, m, k) => `${openaiClient.python(b, k)}
r = client.responses.create(
    model=${q(m)},
    input="hi",
)
print(r.output_text)`,
    node: (b, m, k) => `${openaiClient.node(b, k)}
const r = await client.responses.create({
  model: ${q(m)},
  input: "hi",
});
console.log(r.output_text);`,
  },
  anthropic: {
    name: "Anthropic",
    note: "Messages API；Claude Code 读 ANTHROPIC_AUTH_TOKEN，填同一个密钥",
    pick: "chat",
    base: (u) => u,
    baseEnv: "ANTHROPIC_BASE_URL",
    keyEnv: "ANTHROPIC_API_KEY",
    keyHeader: "x-api-key",
    call: (m, k) => ({ path: "/v1/messages", headers: [`x-api-key: ${k}`, "anthropic-version: 2023-06-01"], body: { model: m, max_tokens: 1024, messages: [{ role: "user", content: "hi" }] } }),
    python: (b, m, k) => `import anthropic

client = anthropic.Anthropic(
    base_url=${q(b)},
    api_key=${q(k)},
)
message = client.messages.create(
    model=${q(m)},
    max_tokens=1024,
    messages=[{"role": "user", "content": "hi"}],
)
print(message.content[0].text)`,
    node: (b, m, k) => `import Anthropic from "@anthropic-ai/sdk";

const client = new Anthropic({
  baseURL: ${q(b)},
  apiKey: ${q(k)},
});
const message = await client.messages.create({
  model: ${q(m)},
  max_tokens: 1024,
  messages: [{ role: "user", content: "hi" }],
});
console.log(message.content[0].text);`,
  },
  gemini: {
    name: "Gemini",
    note: "Google 的 generateContent API（v1beta）；Gemini CLI 与 google-genai SDK 使用它",
    pick: "chat",
    base: (u) => u,
    baseEnv: "GOOGLE_GEMINI_BASE_URL",
    keyEnv: "GEMINI_API_KEY",
    keyHeader: "x-goog-api-key",
    call: (m, k) => ({ path: `/v1beta/models/${m}:generateContent`, headers: [`x-goog-api-key: ${k}`], body: { contents: [{ parts: [{ text: "hi" }] }] } }),
    python: (b, m, k) => `from google import genai

client = genai.Client(
    api_key=${q(k)},
    http_options={"base_url": ${q(b)}},
)
r = client.models.generate_content(
    model=${q(m)},
    contents="hi",
)
print(r.text)`,
    node: (b, m, k) => `import { GoogleGenAI } from "@google/genai";

const ai = new GoogleGenAI({
  apiKey: ${q(k)},
  httpOptions: { baseUrl: ${q(b)} },
});
const r = await ai.models.generateContent({
  model: ${q(m)},
  contents: "hi",
});
console.log(r.text);`,
  },
  systemone: {
    name: "System One",
    note: "TypeSafe 的决策 API：Jev、Clef 等决策模型按类型（choice、noul、score）回答关于 state 的问题并给出置信度；Clef 还能读 images 里的图",
    pick: "decide",
    base: (u) => `${u}/v1`,
    keyHeader: "Authorization: Bearer",
    call: (m, k) => ({ path: "/systemone", headers: [bearer(k)], body: { model: m, ...decision } }),
    python: (b, m, k) => `import requests

r = requests.post(
    ${q(`${b}/systemone`)},
    headers={"Authorization": ${q(`Bearer ${k}`)}},
    json={
        "model": ${q(m)},
        "state": {"message": "My order never arrived, refund it"},
        "questions": {
            "team": {
                "type": "choice",
                "instructions": "Which team should answer the message?",
                "criteria": {
                    "billing": "Payments and refunds",
                    "shipping": "Deliveries",
                    "other": "Anything else",
                },
            },
        },
    },
)
answer = r.json()["answers"]["team"]
print(answer["choice"], answer["confidence"])`,
    node: (b, m, k) => `const r = await fetch(${q(`${b}/systemone`)}, {
  method: "POST",
  headers: {
    Authorization: ${q(`Bearer ${k}`)},
    "Content-Type": "application/json",
  },
  body: JSON.stringify({
    model: ${q(m)},
    state: { message: "My order never arrived, refund it" },
    questions: {
      team: {
        type: "choice",
        instructions: "Which team should answer the message?",
        criteria: {
          billing: "Payments and refunds",
          shipping: "Deliveries",
          other: "Anything else",
        },
      },
    },
  }),
});
const answer = (await r.json()).answers.team;
console.log(answer.choice, answer.confidence);`,
  },
  images: {
    name: "图片",
    note: "OpenAI 的 Images API，生成或修改图片，返回 base64；不写 model 时用 MCP 页内置工具里选的生图模型",
    pick: "media",
    media: "生图",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    keyHeader: "Authorization: Bearer",
    call: (_, k) => ({ path: "/images/generations", headers: [bearer(k)], body: { prompt: "a magpie on a branch, watercolor", size: "1024x1024" } }),
    python: (b, _, k) => `import base64
${openaiClient.python(b, k)}
r = client.images.generate(
    prompt="a magpie on a branch, watercolor",
    size="1024x1024",
)
with open("magpie.png", "wb") as f:
    f.write(base64.b64decode(r.data[0].b64_json))`,
    node: (b, _, k) => `import fs from "node:fs";
${openaiClient.node(b, k)}
const r = await client.images.generate({
  prompt: "a magpie on a branch, watercolor",
  size: "1024x1024",
});
fs.writeFileSync("magpie.png", Buffer.from(r.data[0].b64_json, "base64"));`,
  },
  videos: {
    name: "视频",
    note: "OpenAI 格式的 Videos API：提交后按 id 查询，完成后下载 mp4；不写 model 时用 MCP 页内置工具里选的视频模型",
    pick: "media",
    media: "视频",
    base: (u) => `${u}/v1`,
    keyHeader: "Authorization: Bearer",
    call: (_, k) => ({ path: "/videos", headers: [bearer(k)], body: { prompt: "a magpie taking off from a branch, slow motion" } }),
    python: (b, _, k) => `import time
import requests

base = ${q(b)}
headers = {"Authorization": ${q(`Bearer ${k}`)}}

video = requests.post(
    f"{base}/videos",
    headers=headers,
    json={"prompt": "a magpie taking off from a branch, slow motion"},
).json()
while video["status"] in ("queued", "in_progress"):
    time.sleep(5)
    video = requests.get(f"{base}/videos/{video['id']}", headers=headers).json()

if video["status"] == "completed":
    mp4 = requests.get(f"{base}/videos/{video['id']}/content", headers=headers)
    with open("magpie.mp4", "wb") as f:
        f.write(mp4.content)
else:
    print(video["status"], video.get("error"))`,
    node: (b, _, k) => `import fs from "node:fs";

const base = ${q(b)};
const headers = {
  Authorization: ${q(`Bearer ${k}`)},
  "Content-Type": "application/json",
};

let video = await fetch(\`\${base}/videos\`, {
  method: "POST",
  headers,
  body: JSON.stringify({ prompt: "a magpie taking off from a branch, slow motion" }),
}).then((r) => r.json());
while (video.status === "queued" || video.status === "in_progress") {
  await new Promise((r) => setTimeout(r, 5000));
  video = await fetch(\`\${base}/videos/\${video.id}\`, { headers }).then((r) => r.json());
}

if (video.status === "completed") {
  const mp4 = await fetch(\`\${base}/videos/\${video.id}/content\`, { headers });
  fs.writeFileSync("magpie.mp4", Buffer.from(await mp4.arrayBuffer()));
} else {
  console.log(video.status, video.error);
}`,
  },
} satisfies Record<string, Flavor>;

export type FlavorID = keyof typeof flavors;

export const shells: { value: Shell; label: string }[] = [
  { value: "windows", label: "Windows" },
  { value: "unix", label: "macOS · Linux" },
];

// the shell examples start as the one this browser's system has
export const homeShell = (): Shell => (/^Win/.test(navigator.platform) ? "windows" : "unix");

export function langsFor(f: Flavor): { value: Lang; label: string }[] {
  // no SDK speaks System One or the Videos API, so no variable sets them up
  const env = f.baseEnv ? [{ value: "shell" as Lang, label: "环境变量" }] : [];
  return [...env, { value: "curl", label: "curl" }, { value: "python", label: "Python" }, { value: "node", label: "Node.js" }];
}

// pretty lays a JSON body out as the vendors' docs do: two spaces a level,
// a value kept on its line while the line stays short
const flat = (v: Json): string =>
  Array.isArray(v) ? `[${v.map(flat).join(", ")}]` : v !== null && typeof v === "object" ? `{${Object.entries(v).map(([k, x]) => `${q(k)}: ${flat(x)}`).join(", ")}}` : JSON.stringify(v);
export function pretty(v: Json, pad = "", lead = -1): string {
  const one = flat(v);
  if (v === null || typeof v !== "object" || (lead >= 0 && pad.length + lead + one.length <= 72)) return one;
  const inner = `${pad}  `;
  const items = Array.isArray(v) ? v.map((x) => inner + pretty(x, inner, 0)) : Object.entries(v).map(([k, x]) => `${inner}${q(k)}: ${pretty(x, inner, k.length + 4)}`);
  return Array.isArray(v) ? `[\n${items.join(",\n")}\n${pad}]` : `{\n${items.join(",\n")}\n${pad}}`;
}

// A word each shell takes as it is, quoted only where it has to be: a key
// of the user's own may hold any symbol (", $, `, ', !), a model id
// brackets ([1m]) that zsh would glob, and a comma makes PowerShell pass
// a list.
const plain = /^[\w%+=:./-]+$/;
const shWord = (s: string) => (plain.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`);
// in "…" for its spaces, unless it holds what that shell expands in there
const shString = (s: string) => (/[$`"\\!]/.test(s) ? `'${s.replaceAll("'", `'\\''`)}'` : `"${s}"`);
const psWord = (s: string) => (plain.test(s) ? s : `'${s.replace(/['‘’‚‛]/g, "$&$&")}'`);
const psString = (s: string) => (/[$`"“”„]/.test(s) ? `'${s.replace(/['‘’‚‛]/g, "$&$&")}'` : `"${s}"`);
// "…" as the C runtime splits a command line: \" for a quote, and the
// backslashes before one doubled
const winArg = (s: string) => (plain.test(s) ? s : `"${s.replace(/(\\*)"/g, '$1$1\\"').replace(/(\\+)$/, "$1$1")}"`);

function curl({ path, headers, body }: Call, base: string, shell: Shell): string {
  const url = base + path;
  const hs = [...headers, "Content-Type: application/json"];
  const json = pretty(body);
  // curl reads [ ] { } in a URL as a range unless told not to
  const g = /[[\]{}]/.test(url) ? " -g" : "";
  if (shell === "windows") {
    // a " inside an argument reaches curl.exe differently from Windows
    // PowerShell 5.1 and from PowerShell 7; after --% the line goes to it
    // as it stands, on one line, quoted as the C runtime reads it
    if (hs.some((h) => h.includes('"'))) return `@'\n${json}\n'@ | curl.exe --%${g} ${winArg(url)} ${hs.map((h) => `-H ${winArg(h)}`).join(" ")} --data-binary "@-"`;
    return [`@'\n${json}\n'@ | curl.exe${g} ${psWord(url)}`, ...hs.map((h) => `  -H ${psString(h)}`), `  --data-binary "@-"`].join(" `\n");
  }
  const data = json.replaceAll("'", `'\\''`).replaceAll("\n", "\n  ");
  return [`curl${g} ${shWord(url)}`, ...hs.map((h) => `  -H ${shString(h)}`), `  -d '${data}'`].join(" \\\n");
}

// snippet is the example in lang, for a client of flavor f
export function snippet(f: Flavor, lang: Lang, shell: Shell, base: string, model: string, key: string): string {
  if (lang === "shell" && f.baseEnv && f.keyEnv) {
    const vars = [[f.baseEnv, base], [f.keyEnv, key]];
    return vars.map(([k, v]) => (shell === "windows" ? `$env:${k} = ${psString(v)}` : `export ${k}=${shString(v)}`)).join("\n");
  }
  if (lang === "python") return f.python(base, model, key);
  if (lang === "node") return f.node(base, model, key);
  return curl(f.call(model, key), base, shell);
}
