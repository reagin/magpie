import type { Count } from "@/api/masking.api";

// each kind of value masking finds, by its name
const kinds: Record<string, string> = {
  API_KEY: "API 密钥", PRIVATE_KEY: "私钥", TOKEN: "Token", PASSWORD: "密码", SECRET: "机密",
  EMAIL: "邮箱", PHONE: "手机号", ID_CARD: "身份证号", BANK_CARD: "银行卡号",
  PERSON: "姓名", ADDRESS: "地址", ACCOUNT: "账号",
  SSN: "社会安全号", PASSPORT: "护照号", IBAN: "IBAN", BIRTHDAY: "生日", MAC: "MAC 地址", SERIAL: "序列号",
  USERNAME: "用户名", HOSTNAME: "电脑名", IP: "IP 地址", BUCKET: "存储桶", TERM: "你的词",
};
export const kindName = (k: string) => kinds[k] ?? k;

// the kinds that are secrets, which the Secrets filter keeps
export const secretKinds = ["API_KEY", "PRIVATE_KEY", "TOKEN", "PASSWORD", "SECRET"];

// who found a value
const finders: Record<string, string> = { rule: "规则", yours: "你的规则", word: "你的词", model: "本地模型", known: "之前见过" };
export const byName = (b: string) => finders[b] ?? b;

// a kind's colour is its place in the period's ranking, so the filter,
// the rows and the values say a kind in one colour
const tones = ["bg-chart-1", "bg-chart-2", "bg-chart-3", "bg-chart-4", "bg-chart-5", "bg-chart-6", "bg-chart-7"];
export function toneOf(k: string, ranked: Count[]) {
  let i = ranked.findIndex((x) => x.name === k);
  if (i < 0) i = [...k].reduce((a, c) => (a * 31 + c.charCodeAt(0)) >>> 0, 0);
  return tones[i % tones.length];
}

// what a value looks like masked: what it starts with, the rest dots
export function shapeOf(head: string | undefined, len: number) {
  const h = head ?? "";
  return h + "•".repeat(Math.max(1, Math.min(len - [...h].length, 8)));
}
