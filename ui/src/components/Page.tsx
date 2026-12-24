import { cn } from "@/lib/utils";

/** Page heading plus whatever sits opposite it (legend, actions). */
export function PageHead({ title, note, children }: { title: string; note?: string; children?: React.ReactNode }) {
  return (
    <div className="mb-5 flex min-h-9 flex-wrap items-center justify-between gap-x-6 gap-y-2">
      <div>
        <h1 className="text-[22px] leading-tight font-semibold tracking-tight">{title}</h1>
        {note && <p className="mt-1 max-w-[70ch] text-muted-foreground">{note}</p>}
      </div>
      {children}
    </div>
  );
}

export function SectionTitle({ children }: { children: React.ReactNode }) {
  return <h2 className="mb-3 text-base font-semibold tracking-tight">{children}</h2>;
}

/** Loading, empty and error text, in one voice. */
export function Notice({ tone, children }: { tone?: "failed"; children: React.ReactNode }) {
  return (
    <p
      role={tone ? "alert" : "status"}
      className={cn("rounded-xl px-4 py-3", tone ? "bg-failed-bg text-failed" : "bg-band text-muted-foreground")}
    >
      {children}
    </p>
  );
}

/** Numbers in a row, without boxing each one. */
export function Figures({ items }: { items: { label: string; value: string; failed?: boolean }[] }) {
  return (
    <dl className="flex flex-wrap gap-x-12 gap-y-4">
      {items.map((i) => (
        <div key={i.label} className="flex flex-col-reverse">
          <dt className="text-[13px] text-muted-foreground">{i.label}</dt>
          <dd className={cn("text-2xl leading-tight font-semibold tracking-tight", i.failed && "text-failed")}>
            {i.value}
          </dd>
        </div>
      ))}
    </dl>
  );
}
