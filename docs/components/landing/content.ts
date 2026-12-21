// The replay uses the interactive link selectors and a shortened deployment
// transcript from the example application in README.md.
import type { ReplayLine, ReplaySegment } from "./terminal-replay";

type Stage = { name: string; parent?: string; start?: number; end?: number };

/**
 * The checklist `coolship deploy` draws in a terminal, as rows the replay
 * redraws in place: the spinner (Bubbles' Dot) and a clock on whatever is
 * open, ✓ and the duration on what finished, and the stages not reached yet
 * dim, aligned on the same 30 columns as internal/ui/checklist.go. The
 * durations are those of the example application's deployment in README.md;
 * the snapshots between them are compressed so the replay stays short.
 */
function deployChecklist(): ReplayLine[] {
  const spinner = ["⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"];
  const clock = (s: number) =>
    `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  const row = (glyph: string, label: string, width: number, time: string) =>
    `${glyph} ${label}${" ".repeat(Math.max(width - label.length, 1))}${time}`;
  const stages: Stage[] = [
    { name: "build", start: 1, end: 42 },
    { name: "rolling update", start: 42, end: 50 },
    { name: "container", parent: "rolling update", start: 45, end: 51 },
    { name: "cleanup", parent: "rolling update", start: 51, end: 51 },
  ];
  const snapshots = [0, 1, 7, 15, 24, 33, 41, 42, 45, 48, 50, 51, 52];
  const shown = new Map<string, string>();
  const lines: ReplayLine[] = [];

  snapshots.forEach((now, tick) => {
    const glyph = spinner[tick % spinner.length];
    const finished = now >= 52;
    const head = finished
      ? `✓ Deployed coolship-example to production in ${clock(now)}`
      : row(glyph, now === 0 ? "Deployment queued" : "Deployment in progress", 30, clock(now));
    const next: Array<[string, string, ReplayLine["kind"]]> = [["head", head, "out"]];
    for (const stage of stages) {
      const { name, start = Infinity, end = Infinity } = stage;
      // Container and cleanup run inside the rolling update and are drawn
      // under it once it has started.
      const nested = stage.parent !== undefined && now >= (stages.find((s) => s.name === stage.parent)?.start ?? Infinity);
      const indent = nested ? "    " : "  ";
      const width = nested ? 26 : 28;
      if (now < start || (now === start && start === end && !finished))
        next.push([name, `${indent}  ${name}`, "dim"]);
      else if (now < end) next.push([name, `${indent}${row(glyph, name, width, clock(now - start))}`, "out"]);
      else next.push([name, `${indent}${row("✓", name, width, clock(end - start))}`, "out"]);
    }
    let first = true;
    for (const [id, text, kind] of next) {
      if (shown.get(id) === text) continue;
      shown.set(id, text);
      lines.push({ id, text, kind, delay: first ? (tick === 0 ? 1100 : 380) : 0 });
      first = false;
    }
  });
  return lines;
}

export const replayScript: ReplaySegment[] = [
  {
    command: "coolship link",
    output: [
      { text: "┃ Select project", delay: 500 },
      { text: "┃ > Personal", delay: 350 },
      { text: "┃   Sandbox", delay: 0 },
      { text: "┃ Select environment", delay: 500 },
      { text: "┃ > production", delay: 350 },
      { text: "┃   staging", delay: 0 },
      { text: "┃ Select application", delay: 500 },
      { text: "┃ > coolship-example", delay: 350 },
      { text: "┃   worker", delay: 0 },
      { text: "┃ ✓ Write coolship.toml", delay: 500 },
      { text: "┃ coolship-example is linked." },
    ],
  },
  {
    command: "coolship deploy",
    output: [
      { text: "→ coolship-example", delay: 500 },
      { text: "→ production" },
      { text: "" },
      ...deployChecklist(),
      { text: "https://coolship.example.com", delay: 400 },
    ],
  },
];

export const workflow = [
  {
    command: "coolship login",
    description: "Connect to your Coolify instance once.",
    href: "/docs/commands/login",
  },
  {
    command: "coolship link",
    description: "From your repository, choose the app you want to work on.",
    href: "/docs/commands/link",
  },
  {
    command: "coolship deploy",
    description: "Deploy the branch configured in Coolify and watch it finish.",
    href: "/docs/commands/deploy",
  },
];

export const builtIns = [
  {
    value: "monorepo",
    label: "Monorepos",
    title: "Choose an app in a monorepo",
    description: "Give each app a target and deploy the one you’re working on.",
    command: "coolship deploy --target api",
    href: "/docs/guides/monorepos",
    linkLabel: "Target and TOML examples",
  },
  {
    value: "previews",
    label: "Previews",
    title: "Deploy a pull request preview",
    description: "Run a preview after the Coolify webhook registers the pull request.",
    command: "coolship preview --pr 42",
    href: "/docs/guides/ci#preview-a-pull-request",
    linkLabel: "Preview and CI examples",
  },
  {
    value: "variables",
    label: "Variables",
    title: "Pull the app’s variables",
    description: "Write the variables you can read from Coolify to your local .env file.",
    command: "coolship env pull",
    href: "/docs/guides/environment-variables",
    linkLabel: "Environment variables guide",
  },
  {
    value: "dev",
    label: "Local dev",
    title: "Use the app’s variables locally",
    description: "Run your development command with the linked app’s runtime variables.",
    command: "coolship dev -- npm run dev",
    href: "/docs/commands/dev",
    linkLabel: "Local development reference",
  },
  {
    value: "domain",
    label: "Domains",
    title: "Set the app’s domain",
    description: "Review a new domain before applying it to the linked app.",
    command: "coolship domain set app.example.com",
    href: "/docs/commands/domain",
    linkLabel: "Domains and redirects reference",
  },
  {
    value: "json",
    label: "JSON",
    title: "Read status from a script",
    description: "Get the application status as structured JSON on stdout.",
    command: "coolship status --format json",
    href: "/docs/platform/output",
    linkLabel: "JSON and log output examples",
  },
  {
    value: "doctor",
    label: "Diagnostics",
    title: "Check the project’s setup",
    description: "Check the repository, binding, credentials, and server connection.",
    command: "coolship doctor",
    href: "/docs/commands/doctor",
    linkLabel: "Diagnostics reference",
  },
];
