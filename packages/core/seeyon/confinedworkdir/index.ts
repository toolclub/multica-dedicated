/** JSON field on the shared Agent resource. seeyon: confined workdir. */
export const confinedWorkdirField = "confined_workdir" as const;

export function readConfinedWorkdir(agent: {
  confined_workdir?: string | null;
}): string {
  return agent.confined_workdir?.trim() ?? "";
}
