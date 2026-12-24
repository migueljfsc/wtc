// Wording for one step of a change's route. No "@/" imports: Node's test runner
// loads this file directly.
export type StepState = "done" | "failed" | "progress";

const WORDS = {
  build: { done: "Built", failed: "Build failed", progress: "Building" },
  merge: { done: "Merged", failed: "Merge failed", progress: "Merging" },
  deploy: { done: "Deployed", failed: "Deploy failed", progress: "Deploying" },
};

export function step(kind: keyof typeof WORDS, status: string): { label: string; state: StepState } {
  if (status === "degraded") return { label: "Degraded", state: "failed" };
  const state = status === "failed" ? "failed" : status === "started" ? "progress" : "done";
  return { label: WORDS[kind][state], state };
}
