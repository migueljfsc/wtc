import { Drawer } from "@/components/Drawer";
import { Notice } from "@/components/Page";
import { StatusBadge } from "@/components/StatusBadge";
import { AroundPanel, FIRST_WINDOW } from "@/components/timeline/AroundPanel";
import { dateTime } from "@/lib/format";
import { useBlast } from "@/lib/queries";

/** An alert and the changes most likely behind it. */
export function AlertPanel({ id, onClose }: { id: string; onClose: () => void }) {
  // The ranking's answer carries the alert itself, so one request fills both.
  const blast = useBlast(id, FIRST_WINDOW);
  const alert = blast.data?.anchor;
  return (
    <Drawer open onClose={onClose} title={alert?.title ?? "Alert"}>
      {blast.isLoading && <Notice>Loading the alert…</Notice>}
      {(blast.error || (blast.data && !alert)) && (
        <Notice tone="failed">This alert didn’t load. It may have been deleted, or the wtc server isn’t reachable.</Notice>
      )}
      {alert && (
        <div className="space-y-7">
          <section>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <StatusBadge kind={alert.kind} status={alert.status} />
              <span className="text-muted-foreground">Since {dateTime(alert.ts)}</span>
            </div>
            <p className="mt-1 text-muted-foreground">
              {[alert.service, alert.env].filter(Boolean).join(" in ")}
              {alert.url && (
                <>
                  {" "}
                  <a href={alert.url} target="_blank" rel="noreferrer" className="font-medium text-primary underline-offset-4 hover:underline">
                    Open the alert
                  </a>
                </>
              )}
            </p>
          </section>
          <AroundPanel alert={alert} />
        </div>
      )}
    </Drawer>
  );
}
