import { useEffect, useRef, useState, type ChangeEvent } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import type { Theme } from "@/api/appearance.api";
import { getSession, setAvatar } from "@/api/session.api";
import { ChoiceField, SettingRow, SettingsSection } from "@/components/settings-form";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useLookSave } from "@/hooks/use-settings";
import { queryClient, sessionKey } from "@/lib/query-client";
import { useAppearance } from "@/providers/appearance";
import { avatarFileProblem, avatarTypes, preparePicture } from "@/utils/avatar-image";
import { AccentPicker } from "./accent-picker";
import { AvatarDialog } from "./avatar-dialog";

// UserSection is who signs in to this page and how it looks to them:
// their picture, picked, cropped and saved here or taken away, their
// name, which the deployment's environment sets, and the page's theme and
// accent, the same in every browser.
export function UserSection() {
  const look = useAppearance();
  const saveLook = useLookSave();
  const session = useQuery({ queryKey: sessionKey, queryFn: getSession });
  const user = session.data?.user ?? "";
  const avatar = session.data?.avatar;
  const file = useRef<HTMLInputElement>(null);
  // the picture picked, while it is cropped
  const [src, setSrc] = useState<string | null>(null);
  useEffect(() => () => {
    if (src) URL.revokeObjectURL(src);
  }, [src]);
  const save = useMutation({
    mutationFn: setAvatar,
    onSuccess: (s, image) => {
      queryClient.setQueryData(sessionKey, s);
      setSrc(null);
      toast.success(image ? "已更换头像" : "已移除头像");
    },
    onError: (e, image) => toast.error(image ? "保存头像失败" : "移除头像失败", { description: e.message }),
  });
  const pick = async (e: ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0];
    e.target.value = "";
    if (!f) return;
    const problem = avatarFileProblem(f);
    if (problem) return void toast.error("无法使用这张图片", { description: problem });
    try {
      setSrc(await preparePicture(f));
    } catch {
      toast.error("无法使用这张图片", { description: "浏览器读不了这个文件" });
    }
  };

  return (
    <>
      <SettingsSection title="账号">
        <SettingRow label="头像" hint="PNG、JPEG 或 WebP 图片，裁成圆形后保存">
          <UserAvatar name={user} src={avatar} className="size-6 text-[11px]" />
          <Button variant="ghost" onClick={() => file.current?.click()}>{avatar ? "更换…" : "上传…"}</Button>
          {avatar && <Button variant="ghost" onClick={() => save.mutate("")}>移除</Button>}
          <input ref={file} type="file" accept={avatarTypes.join(",")} className="hidden" tabIndex={-1} onChange={(e) => void pick(e)} />
        </SettingRow>
        <SettingRow label="用户名" hint="登录用的用户名与密码由部署时的 MAGPIE_ADMIN_USER 和 MAGPIE_ADMIN_PASSWORD 设定">
          <span className="font-mono text-xs text-muted-foreground select-text">{user || "—"}</span>
        </SettingRow>
      </SettingsSection>
      <SettingsSection title="外观">
        <SettingRow label="主题" hint="登录页与管理页都按这里显示，所有浏览器一致">
          <ChoiceField label="主题" value={look.theme} onChange={(v) => saveLook({ theme: v as Theme })} choices={[{ value: "system", label: "跟随系统" }, { value: "light", label: "浅色" }, { value: "dark", label: "深色" }]} />
        </SettingRow>
        <SettingRow label="强调色" hint="按钮、链接与焦点的颜色；深浅两种主题会各自调整到清晰可读">
          <AccentPicker value={look.accent} onChange={(v) => saveLook({ accent: v })} />
        </SettingRow>
      </SettingsSection>
      {src && <AvatarDialog src={src} busy={save.isPending} onCancel={() => setSrc(null)} onSave={(image) => save.mutate(image)} />}
    </>
  );
}
