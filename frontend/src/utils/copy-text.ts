// copyText puts text on the clipboard: by the Clipboard API where the page
// may use it (https, localhost), else by the page's copy command, which a
// gateway reached over the LAN by plain http still allows.
export async function copyText(text: string): Promise<void> {
  if (window.isSecureContext && navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // the page's own command below may still be allowed
    }
  }
  const was = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  // inside an open dialog, so its focus trap lets the box be selected
  const host = was?.closest("[role=dialog]") ?? document.body;
  const box = document.createElement("textarea");
  box.value = text;
  box.readOnly = true;
  box.style.cssText = "position:fixed;top:0;left:0;width:1px;height:1px;opacity:0;pointer-events:none";
  host.append(box);
  box.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } finally {
    box.remove();
    was?.focus({ preventScroll: true });
  }
  if (!ok) throw new Error("浏览器不允许这个页面写入剪贴板");
}
