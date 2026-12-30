/** What a tool said when something failed. A long text scrolls, also with the keyboard. */
export function ErrorText({ children }: { children?: string }) {
  if (!children) return null;
  return (
    <p tabIndex={0} className="mt-1.5 max-h-40 overflow-auto text-[13px] break-words whitespace-pre-wrap text-failed">
      {children}
    </p>
  );
}
