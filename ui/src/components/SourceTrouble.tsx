import { useDoctor } from "@/lib/queries";
import { sourceTrouble } from "@/lib/sourceTrouble";

/** Sources that are set up but don't get through, and why. Nothing when all do. */
export function SourceTrouble({ className }: { className?: string }) {
  const trouble = sourceTrouble(useDoctor(15_000).data);
  if (trouble.length === 0) return null;
  return (
    <div role="alert" className={className}>
      <ul>
        {trouble.map((t) => (
          <li key={t.source + t.what} className="mb-1.5 rounded-xl bg-failed-bg px-4 py-3 text-failed">
            <span className="font-semibold">{t.source}</span> {t.what}
            <span className="mt-0.5 block text-[13px] break-words">{t.why}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
