// The kinds of value masking finds, by the names the page gives them:
// the masking records and Settings › Privacy say a kind alike.

const names: Record<string, string> = {
  API_KEY: "API 密钥", PRIVATE_KEY: "私钥", TOKEN: "Token", PASSWORD: "密码", SECRET: "机密",
  EMAIL: "邮箱", PHONE: "手机号", ID_CARD: "身份证号", BANK_CARD: "银行卡号",
  PERSON: "姓名", ADDRESS: "地址", ACCOUNT: "账号",
  SSN: "社会安全号", PASSPORT: "护照号", IBAN: "IBAN", BIRTHDAY: "生日", MAC: "MAC 地址", SERIAL: "序列号",
  USERNAME: "用户名", HOSTNAME: "电脑名", IP: "IP 地址", BUCKET: "存储桶", TERM: "你的词",
};
export const kindName = (k: string) => names[k] ?? k;

// the kinds that are secrets, masked while the secrets are
export const secretKinds = ["API_KEY", "PRIVATE_KEY", "TOKEN", "PASSWORD", "SECRET"];

// the kinds of personal data, masked while personal data is
export const personalKinds = ["EMAIL", "PHONE", "ID_CARD", "BANK_CARD", "PERSON", "ADDRESS", "ACCOUNT", "SSN", "PASSPORT", "IBAN", "BIRTHDAY", "MAC", "SERIAL", "USERNAME", "HOSTNAME", "IP", "BUCKET"];

// ruleKind is a rule's kind as its placeholders have it (redact.RuleKind)
export function ruleKind(k: string) {
  const x = k.trim().toUpperCase().replace(/[ .-]/g, "_").replace(/[^A-Z0-9_]/g, "").replace(/^_+|_+$/g, "");
  return x || "CUSTOM";
}
