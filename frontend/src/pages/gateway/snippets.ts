// How a client connects to the gateway, in each API it speaks: the base
// URL it takes, the variables an SDK reads, and a first request in curl,
// Python and Node.js. Images and videos name no model: the gateway makes
// them with the one picked in the MCP page's built-in tools (media).

type Curl = { url: string; headers: string[]; body: string };

export type Flavor = {
  name: string;
  note: string;
  base: (url: string) => string;
  baseEnv: string;
  keyEnv: string;
  curl: (b: string, m: string, k: string) => Curl;
  python: (b: string, m: string, k: string) => string;
  node: (b: string, m: string, k: string) => string;
  // media is the built-in tool whose model a request naming none is made
  // with, where the flavor takes no chat model
  media?: string;
};

export const flavors = {
  openai: {
    name: "OpenAI",
    note: "Chat Completions，多数工具使用的 API。任何可设置 OpenAI base URL 的工具都能用。",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    curl: (b, m, k) => ({ url: `${b}/chat/completions`, headers: [`Authorization: Bearer ${k}`], body: `{"model": "${m}",\n "messages": [{"role": "user", "content": "hi"}]}` }),
    python: (b, m, k) => `from openai import OpenAI

client = OpenAI(base_url="${b}", api_key="${k}")
r = client.chat.completions.create(
    model="${m}",
    messages=[{"role": "user", "content": "hi"}],
)
print(r.choices[0].message.content)`,
    node: (b, m, k) => `import OpenAI from "openai";

const client = new OpenAI({ baseURL: "${b}", apiKey: "${k}" });
const r = await client.chat.completions.create({
  model: "${m}",
  messages: [{ role: "user", content: "hi" }],
});
console.log(r.choices[0].message.content);`,
  },
  responses: {
    name: "Responses",
    note: "OpenAI 较新的 API：推理、内置工具项、加密推理。Codex 使用它。",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    curl: (b, m, k) => ({ url: `${b}/responses`, headers: [`Authorization: Bearer ${k}`], body: `{"model": "${m}", "input": "hi"}` }),
    python: (b, m, k) => `from openai import OpenAI

client = OpenAI(base_url="${b}", api_key="${k}")
r = client.responses.create(model="${m}", input="hi")
print(r.output_text)`,
    node: (b, m, k) => `import OpenAI from "openai";

const client = new OpenAI({ baseURL: "${b}", apiKey: "${k}" });
const r = await client.responses.create({ model: "${m}", input: "hi" });
console.log(r.output_text);`,
  },
  anthropic: {
    name: "Anthropic",
    note: "Messages API。Claude Code 读取 ANTHROPIC_AUTH_TOKEN 而非密钥。",
    base: (u) => u,
    baseEnv: "ANTHROPIC_BASE_URL",
    keyEnv: "ANTHROPIC_API_KEY",
    curl: (b, m, k) => ({ url: `${b}/v1/messages`, headers: [`x-api-key: ${k}`, "anthropic-version: 2023-06-01"], body: `{"model": "${m}", "max_tokens": 1024,\n "messages": [{"role": "user", "content": "hi"}]}` }),
    python: (b, m, k) => `import anthropic

client = anthropic.Anthropic(
    base_url="${b}", api_key="${k}",
)
m = client.messages.create(
    model="${m}",
    max_tokens=1024,
    messages=[{"role": "user", "content": "hi"}],
)
print(m.content[0].text)`,
    node: (b, m, k) => `import Anthropic from "@anthropic-ai/sdk";

const client = new Anthropic({ baseURL: "${b}", apiKey: "${k}" });
const m = await client.messages.create({
  model: "${m}",
  max_tokens: 1024,
  messages: [{ role: "user", content: "hi" }],
});
console.log(m.content[0].text);`,
  },
  gemini: {
    name: "Gemini",
    note: "Google 的 generateContent API（v1beta）。Gemini CLI 和 google-genai SDK 使用它。",
    base: (u) => u,
    baseEnv: "GOOGLE_GEMINI_BASE_URL",
    keyEnv: "GEMINI_API_KEY",
    curl: (b, m, k) => ({ url: `${b}/v1beta/models/${m}:generateContent`, headers: [`x-goog-api-key: ${k}`], body: `{"contents": [{"parts": [{"text": "hi"}]}]}` }),
    python: (b, m, k) => `from google import genai

client = genai.Client(api_key="${k}", http_options={"base_url": "${b}"})
r = client.models.generate_content(model="${m}", contents="hi")
print(r.text)`,
    node: (b, m, k) => `import { GoogleGenAI } from "@google/genai";

const ai = new GoogleGenAI({
  apiKey: "${k}",
  httpOptions: { baseUrl: "${b}" },
});
const r = await ai.models.generateContent({ model: "${m}", contents: "hi" });
console.log(r.text);`,
  },
  images: {
    name: "图片",
    note: "OpenAI 的 Images API，生成或修改图片。不写 model 时用 MCP 页内置工具里选的生图模型。",
    media: "生图",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    curl: (b, _, k) => ({ url: `${b}/images/generations`, headers: [`Authorization: Bearer ${k}`], body: `{"prompt": "a magpie on a branch, watercolor",\n "size": "1024x1024"}` }),
    python: (b, _, k) => `import base64
from openai import OpenAI

client = OpenAI(base_url="${b}", api_key="${k}")
r = client.images.generate(
    prompt="a magpie on a branch, watercolor",
    size="1024x1024",
)
with open("magpie.png", "wb") as f:
    f.write(base64.b64decode(r.data[0].b64_json))`,
    node: (b, _, k) => `import fs from "node:fs";
import OpenAI from "openai";

const client = new OpenAI({ baseURL: "${b}", apiKey: "${k}" });
const r = await client.images.generate({
  prompt: "a magpie on a branch, watercolor",
  size: "1024x1024",
});
fs.writeFileSync("magpie.png", Buffer.from(r.data[0].b64_json, "base64"));`,
  },
  videos: {
    name: "视频",
    note: "OpenAI 格式的 Videos API：提交后按 id 查询，完成后下载 mp4。不写 model 时用 MCP 页内置工具里选的视频模型。",
    media: "视频",
    base: (u) => `${u}/v1`,
    baseEnv: "OPENAI_BASE_URL",
    keyEnv: "OPENAI_API_KEY",
    curl: (b, _, k) => ({ url: `${b}/videos`, headers: [`Authorization: Bearer ${k}`], body: `{"prompt": "a magpie taking off from a branch, slow motion"}` }),
    python: (b, _, k) => `import time
import requests

base, h = "${b}", {"Authorization": "Bearer ${k}"}
v = requests.post(f"{base}/videos", headers=h,
                  json={"prompt": "a magpie taking off from a branch, slow motion"}).json()
while v["status"] in ("queued", "in_progress"):
    time.sleep(5)
    v = requests.get(f"{base}/videos/{v['id']}", headers=h).json()
with open("magpie.mp4", "wb") as f:
    f.write(requests.get(f"{base}/videos/{v['id']}/content", headers=h).content)`,
    node: (b, _, k) => `import fs from "node:fs";

const base = "${b}";
const h = { Authorization: "Bearer ${k}", "Content-Type": "application/json" };
let v = await (await fetch(\`\${base}/videos\`, {
  method: "POST", headers: h,
  body: JSON.stringify({ prompt: "a magpie taking off from a branch, slow motion" }),
})).json();
while (v.status === "queued" || v.status === "in_progress") {
  await new Promise((r) => setTimeout(r, 5000));
  v = await (await fetch(\`\${base}/videos/\${v.id}\`, { headers: h })).json();
}
const mp4 = await fetch(\`\${base}/videos/\${v.id}/content\`, { headers: h });
fs.writeFileSync("magpie.mp4", Buffer.from(await mp4.arrayBuffer()));`,
  },
} satisfies Record<string, Flavor>;

export type FlavorID = keyof typeof flavors;
export type Lang = "shell" | "curl" | "python" | "node";

export const langs: { value: Lang; label: string }[] = [
  { value: "shell", label: "环境变量" },
  { value: "curl", label: "curl" },
  { value: "python", label: "Python" },
  { value: "node", label: "Node.js" },
];

// snippet is the example in lang, for a client of flavor f
export function snippet(f: Flavor, lang: Lang, base: string, model: string, key: string): string {
  if (lang === "shell") return `export ${f.baseEnv}="${base}"\nexport ${f.keyEnv}="${key}"`;
  if (lang === "curl") {
    const c = f.curl(base, model, key);
    return [`curl ${c.url}`, `  -H "Content-Type: application/json"`, ...c.headers.map((h) => `  -H "${h}"`), `  -d '${c.body.replace(/\n/g, "\n  ")}'`].join(" \\\n");
  }
  return f[lang](base, model, key);
}
