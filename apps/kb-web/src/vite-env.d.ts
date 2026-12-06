/// <reference types="vite/client" />
/// <reference types="vite-plugin-pwa/client" />

declare const __APP_VERSION__: string;

interface ImportMetaEnv {
  /** "1" serves every screen from the in-browser mock backend (src/mock). */
  readonly VITE_API_MOCK?: string;
  /** Absolute API origin when the UI is not served same-origin with the backend; default same-origin. */
  readonly VITE_API_BASE?: string;
}
