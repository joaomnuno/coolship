import Link from "next/link";
import { ShieldCheck } from "lucide-react";
import { Logo } from "@/components/logo";
import { buttonClass } from "@/components/landing/button";
import { CodeBlock } from "@/components/landing/code";
import { builtIns, replayScript, workflow } from "@/components/landing/content";
import { InstallBlock } from "@/components/landing/install-block";
import { SiteNav } from "@/components/landing/nav";
import { Heading, Lede, Section } from "@/components/landing/section";
import { Tabs } from "@/components/landing/tabs";
import { TerminalReplay } from "@/components/landing/terminal-replay";
// import { VideoSlot } from "@/components/landing/video-slot"; // with the Showcase section below
import {
  latestVersion,
  repo,
  // showcasePoster and showcaseVideoUrl come back with the Showcase section
  siteName,
  verifiedCoolifyVersion,
} from "@/lib/site";

function Hero() {
  return (
    <section
      aria-labelledby="hero-title"
      className="hero relative overflow-hidden"
    >
      <div className="mx-auto flex w-full max-w-6xl flex-col items-center px-4 pt-14 pb-8 text-center sm:px-6 sm:pt-24 sm:pb-14">
        <p className="rise inline-flex items-center gap-2 rounded-full border border-fd-border bg-fd-card/60 py-1 pr-3 pl-1.5 font-mono text-xs text-fd-muted-foreground">
          <span className="rounded-full bg-fd-primary/15 px-2 py-0.5 font-semibold text-fd-primary">
            {latestVersion}
          </span>
          A project-local CLI for Coolify
        </p>
        <h1
          id="hero-title"
          className="rise rise-1 mt-6 max-w-4xl text-5xl font-extrabold tracking-[-0.03em] text-balance sm:text-7xl lg:text-[5.5rem] lg:leading-[1.02]"
        >
          Link once, then ship.
        </h1>
        <p className="rise rise-2 mt-6 max-w-2xl text-lg text-pretty text-fd-muted-foreground sm:text-xl">
          Link your repository to its Coolify application, then deploy and read
          logs from the same directory.
        </p>
        <div className="rise rise-3 mt-8 flex flex-wrap items-center justify-center gap-3">
          <a href="#install" className={buttonClass("primary", "lg")}>
            Install {latestVersion}
          </a>
          <Link
            href="/docs/get-started"
            className={buttonClass("secondary", "lg")}
          >
            Quickstart
          </Link>
        </div>
        <InstallBlock
          id="install"
          className="rise rise-4 mt-12 w-full max-w-2xl text-left"
        />
      </div>
    </section>
  );
}

/*
function Showcase() {
  return (
    <Section aria-labelledby="showcase-title" className="pt-4 sm:pt-6">
      <div className="mx-auto max-w-4xl">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div>
            <Heading id="showcase-title">See Coolship in action</Heading>
          </div>
          <p className="max-w-sm text-sm text-fd-muted-foreground">
            From an empty terminal to a deployed, linked application, with the
            build log streaming.
          </p>
        </div>
        <div className="mt-8">
          <VideoSlot
            src={showcaseVideoUrl}
            poster={showcasePoster}
            title="See Coolship in action"
          />
        </div>
      </div>
    </Section>
  );
}
*/

function Workflow() {
  return (
    <Section aria-labelledby="workflow-title">
      <div className="grid gap-8 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] lg:items-center">
        <div>
          <Heading id="workflow-title">From login to deployment</Heading>
          <ol className="mt-6 space-y-4">
            {workflow.map((step) => (
              <li key={step.command} className="border-t border-fd-border pt-3">
                <Link
                  href={step.href}
                  className="font-mono font-semibold text-fd-primary underline-offset-4 hover:underline"
                >
                  {step.command}
                </Link>
                <p className="mt-1 text-sm text-fd-muted-foreground">
                  {step.description}
                </p>
              </li>
            ))}
          </ol>
          <p className="mt-5 text-sm text-fd-muted-foreground">
            Once it’s live, run{" "}
            <Link
              href="/docs/commands/logs"
              className="font-mono font-semibold text-fd-primary underline-offset-4 hover:underline"
            >
              coolship logs
            </Link>{" "}
            to see what the app is doing.
          </p>
        </div>
        <div className="min-w-0">
          <TerminalReplay script={replayScript} title="my-app" />
        </div>
      </div>
    </Section>
  );
}

function Comparison() {
  return (
    <Section aria-labelledby="comparison-title">
      <Heading id="comparison-title">Coolship and coolify-cli</Heading>
      <Lede>
        Coolship works from the repository you have open. Use{" "}
        <a
          href="https://github.com/coollabsio/coolify-cli"
          className="font-mono text-fd-foreground underline underline-offset-4"
        >
          coolify-cli
        </a>{" "}
        to manage servers, teams, and other instance resources. Both share the
        same saved credentials.
      </Lede>
    </Section>
  );
}

function BuiltIns() {
  return (
    <Section aria-labelledby="builtins-title">
      <Heading id="builtins-title">More ways to use Coolship</Heading>
      <Tabs
        label="Built-in features"
        className="mt-8"
        items={builtIns.map((item) => ({
          value: item.value,
          label: item.label,
          content: (
            <div className="grid gap-6 lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] lg:gap-10">
              <div>
                <h3 className="text-xl font-semibold tracking-tight">
                  {item.title}
                </h3>
                <p className="mt-3 text-sm text-pretty text-fd-muted-foreground">
                  {item.description}
                </p>
                <Link
                  href={item.href}
                  className="mt-4 inline-flex items-center gap-1 text-sm font-medium text-fd-primary underline-offset-4 hover:underline"
                >
                  {item.linkLabel}
                </Link>
              </div>
              <CodeBlock className="min-w-0" code={item.command} lang="bash" />
            </div>
          ),
        }))}
      />
    </Section>
  );
}

function Verified() {
  return (
    <div className="mx-auto w-full max-w-6xl px-4 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-4 rounded-2xl border border-fd-primary/25 bg-fd-primary/[0.06] px-6 py-5">
        <p className="flex items-start gap-3">
          <ShieldCheck
            className="mt-0.5 size-5 shrink-0 text-fd-primary"
            aria-hidden="true"
          />
          <span>
            <strong className="font-semibold">
              Verified against Coolify {verifiedCoolifyVersion}.
            </strong>{" "}
            <span className="text-fd-muted-foreground">
              The end-to-end suite ran every command against a live instance.
              Coolify 4.3.19 changes none of the endpoints Coolship calls.
            </span>
          </span>
        </p>
        <Link
          href="/docs/concepts/server-compatibility"
          className="inline-flex items-center gap-1 text-sm font-medium text-fd-primary underline-offset-4 hover:underline"
        >
          What was verified
        </Link>
      </div>
    </div>
  );
}

const footerColumns: Array<{
  title: string;
  links: Array<{ label: string; href: string; external?: boolean }>;
}> = [
  {
    title: "Product",
    links: [
      { label: "Docs", href: "/docs" },
      { label: "Guides", href: "/docs/guides/ci" },
      {
        label: "Changelog",
        href: `${repo.url}/blob/${repo.branch}/CHANGELOG.md`,
        external: true,
      },
      { label: "Releases", href: `${repo.url}/releases`, external: true },
    ],
  },
  {
    title: "Commands",
    links: [
      { label: "link", href: "/docs/commands/link" },
      { label: "deploy", href: "/docs/commands/deploy" },
      { label: "logs", href: "/docs/commands/logs" },
      { label: "env", href: "/docs/commands/env" },
      { label: "preview", href: "/docs/commands/preview" },
      { label: "doctor", href: "/docs/commands/doctor" },
    ],
  },
  {
    title: "Community",
    links: [
      { label: "GitHub", href: repo.url, external: true },
      { label: "Issues", href: `${repo.url}/issues`, external: true },
      { label: "Coolify", href: "https://coolify.io/", external: true },
    ],
  },
  {
    title: "Project",
    links: [
      {
        label: "License (MIT)",
        href: `${repo.url}/blob/${repo.branch}/LICENSE`,
        external: true,
      },
      { label: "Source", href: repo.url, external: true },
      {
        label: "Server compatibility",
        href: "/docs/concepts/server-compatibility",
      },
      { label: "llms.txt", href: "/llms.txt" },
    ],
  },
];

function SiteFooter() {
  return (
    <footer className="border-t border-fd-border">
      <div className="mx-auto grid w-full max-w-6xl gap-10 px-4 py-14 sm:px-6 md:grid-cols-[1.4fr_repeat(4,minmax(0,1fr))]">
        <div className="max-w-xs">
          <Link href="/" className="inline-flex items-center gap-2">
            <Logo className="size-6" />
            <span className="font-semibold tracking-tight">{siteName}</span>
          </Link>
          <p className="mt-3 text-sm text-fd-muted-foreground">
            A project-local developer CLI for Coolify, written in Go and
            released under the MIT license.
          </p>
        </div>
        {footerColumns.map((column) => (
          <nav key={column.title} aria-label={column.title}>
            <h2 className="text-sm font-semibold">{column.title}</h2>
            <ul className="mt-3 space-y-2 text-sm">
              {column.links.map((link) => (
                <li key={link.label}>
                  {link.external ? (
                    <a
                      href={link.href}
                      target="_blank"
                      rel="noreferrer noopener"
                      className="text-fd-muted-foreground hover:text-fd-foreground"
                    >
                      {link.label}
                    </a>
                  ) : (
                    <Link
                      href={link.href}
                      className={`text-fd-muted-foreground hover:text-fd-foreground ${column.title === "Commands" ? "font-mono" : ""}`}
                    >
                      {link.label}
                    </Link>
                  )}
                </li>
              ))}
            </ul>
          </nav>
        ))}
      </div>
      <div className="mx-auto flex w-full max-w-6xl flex-wrap items-center justify-between gap-2 border-t border-fd-border px-4 py-5 text-xs text-fd-muted-foreground sm:px-6">
        <p>
          © {new Date().getFullYear()} João Nuno. Coolship is an independent
          project, not affiliated with Coolify.
        </p>
        <p>Verified against Coolify {verifiedCoolifyVersion}.</p>
      </div>
    </footer>
  );
}

export default function HomePage() {
  return (
    <>
      <SiteNav />
      <main id="main" className="landing flex-1 pb-16 sm:pb-24">
        <Hero />
        {/* The walkthrough recording is not made yet, and the replay below
            carries the same story. Uncomment this line, and the Showcase
            function above, once showcaseVideoUrl in lib/site.ts points at one. */}
        {/* <Showcase /> */}
        <Workflow />
        <BuiltIns />
        <Comparison />
        <Verified />
      </main>
      <SiteFooter />
    </>
  );
}
