/** Runtime configuration injected by /config.js (window.__WTC_CONFIG__). */
export interface RuntimeConfig {
  /** Base URL of the wtc API. Empty string => same origin (proxy setups). */
  apiBaseUrl: string;
  /** Set by the live demo, which has nothing to log out of. */
  demo: boolean;
}

declare global {
  interface Window {
    __WTC_CONFIG__?: Partial<RuntimeConfig>;
  }
}

export const config: RuntimeConfig = {
  apiBaseUrl: window.__WTC_CONFIG__?.apiBaseUrl ?? "",
  demo: window.__WTC_CONFIG__?.demo ?? false,
};
