import { useContext } from "react";
import { AppearanceContext } from "./appearance.context";

export function useAppearance() {
  return useContext(AppearanceContext);
}
