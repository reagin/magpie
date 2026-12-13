import type { ComponentType } from "react";
import type { LucideIcon } from "lucide-react";
import { Activity, ChartNoAxesColumn, Cpu, Gauge, Globe, Info, Palette, Shield, UserRound } from "lucide-react";
import type { SettingsState } from "@/api/settings.api";
import { AboutSection } from "./about-section";
import { AccountSection } from "./account-section";
import { AppearanceSection } from "./appearance-section";
import { ModelsSection } from "./models-section";
import { NetworkSection } from "./network-section";
import { ObservabilitySection } from "./observability-section";
import { PrivacySection } from "./privacy-section";
import { QuotaSection } from "./quota-section";
import { UsageSection } from "./usage-section";

export type Section = { id: string; label: string; icon: LucideIcon; Body: ComponentType<{ s: SettingsState }> };

// the settings dialog's sections, in its order: what the gateway does
// with requests, then who signs in and the page itself
export const settingsGroups: { label: string; sections: Section[] }[] = [
  {
    label: "网关",
    sections: [
      { id: "models", label: "模型", icon: Cpu, Body: ModelsSection },
      { id: "privacy", label: "隐私", icon: Shield, Body: PrivacySection },
      { id: "quota", label: "额度", icon: Gauge, Body: QuotaSection },
      { id: "network", label: "网络", icon: Globe, Body: NetworkSection },
      { id: "observability", label: "可观测性", icon: Activity, Body: ObservabilitySection },
    ],
  },
  {
    label: "系统",
    sections: [
      { id: "account", label: "账号", icon: UserRound, Body: AccountSection },
      { id: "usage", label: "用量", icon: ChartNoAxesColumn, Body: UsageSection },
      { id: "appearance", label: "外观", icon: Palette, Body: AppearanceSection },
      { id: "about", label: "关于", icon: Info, Body: AboutSection },
    ],
  },
];

export const settingsSections = settingsGroups.flatMap((g) => g.sections);
