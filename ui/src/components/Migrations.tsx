import { migrationLabel } from "@/lib/versions";

/** Marks a change that brings database migrations, below its title. */
export function Migrations({ names }: { names?: string[] }) {
  if (!names?.length) return null;
  return (
    <span title={names.join("\n")} className="mt-0.5 block text-[13px] font-medium break-words">
      {migrationLabel(names)}
    </span>
  );
}
