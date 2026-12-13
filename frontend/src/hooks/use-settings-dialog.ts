import { useLocation, useNavigate } from "react-router";

const param = "settings";
type Opened = { settingsOpened?: boolean } | null;

// useSettingsDialog is the settings dialog's place in the address: open
// over whatever page is shown, at one of its sections (empty for the
// first), so the browser's back closes it and a link can open it.
export function useSettingsDialog() {
  const location = useLocation();
  const navigate = useNavigate();
  const section = new URLSearchParams(location.search).get(param);
  const at = (id: string | null, replace: boolean, state: Opened) => {
    const p = new URLSearchParams(location.search);
    if (id === null) p.delete(param);
    else p.set(param, id);
    const search = p.toString();
    navigate({ pathname: location.pathname, search: search ? `?${search}` : "" }, { replace, state });
  };
  const opened = (location.state as Opened)?.settingsOpened;
  return {
    // the section shown, or null while the dialog is shut
    section,
    open: (id = "") => (section === null ? at(id, false, { settingsOpened: true }) : at(id, true, location.state as Opened)),
    // the dialog opened here goes back to where it was opened; one the
    // address opened just drops its part of the address
    close: () => (opened ? navigate(-1) : at(null, true, null)),
  };
}
