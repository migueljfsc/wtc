declare global {
  interface Window {
    __WTC_DEMO__?: boolean;
  }
}

/** The live demo runs the server in the browser, so there is nothing to log out of. */
export const isDemo = window.__WTC_DEMO__ ?? false;
