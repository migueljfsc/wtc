/** The wtc mark: a short route ending at the stop a change has reached. */
export function Logo() {
  return (
    <span className="flex items-center gap-2.5 text-xl font-bold tracking-tight">
      <svg width="46" height="22" viewBox="0 0 46 22" aria-hidden>
        <defs>
          <linearGradient id="wtc-route">
            <stop stopColor="#5B7BFF" />
            <stop offset=".45" stopColor="#9660F0" />
            <stop offset="1" stopColor="#FF4FA8" />
          </linearGradient>
        </defs>
        <rect x="5" y="9.5" width="30" height="3" fill="url(#wtc-route)" />
        <circle cx="5" cy="11" r="4" fill="#5B7BFF" />
        <circle cx="18" cy="11" r="4" fill="#9660F0" />
        <circle cx="35" cy="11" r="10" fill="#FF4FA8" />
      </svg>
      wtc
    </span>
  );
}
