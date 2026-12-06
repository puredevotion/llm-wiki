// Mounts Tamagui and maps the stored theme preference (dark by default) onto a Tamagui theme.
import { useEffect, useSyncExternalStore } from "react";
import { TamaguiProvider } from "tamagui";
import { resolveTheme, useThemePref } from "../lib/themePref";
import { config } from "./config";

const DARK_SCHEME = "(prefers-color-scheme: dark)";

function subscribeScheme(listener: () => void): () => void {
  const query = window.matchMedia(DARK_SCHEME);
  query.addEventListener("change", listener);
  return () => query.removeEventListener("change", listener);
}

const prefersDark = (): boolean => window.matchMedia(DARK_SCHEME).matches;

export function UIProvider({ children }: { children: React.ReactNode }): React.JSX.Element {
  const pref = useThemePref();
  const deviceDark = useSyncExternalStore(subscribeScheme, prefersDark, () => true);
  const theme = resolveTheme(pref, deviceDark);
  // The pre-paint canvas in index.html keys off data-theme, so keep it in step with the choice.
  useEffect(() => {
    document.documentElement.dataset["theme"] = theme;
  }, [theme]);
  return (
    <TamaguiProvider config={config} defaultTheme={theme}>
      {children}
    </TamaguiProvider>
  );
}
