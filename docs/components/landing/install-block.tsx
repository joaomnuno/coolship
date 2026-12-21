import { ExternalLink } from "lucide-react";
import { CopyButton } from "@/components/copy-button";
import { installCommand, installScriptUrl } from "@/lib/site";
import { cn } from "./cn";
import { TerminalFrame, Tokens } from "./code";
import { tokenizeLine } from "./highlight";

const brewCommand = "brew install joaomnuno/tap/coolship";

export function InstallBlock({
  id,
  className,
}: {
  id?: string;
  className?: string;
}) {
  return (
    <div id={id} className={cn("scroll-mt-28", className)}>
      {[
        { title: "macOS · Homebrew", command: brewCommand },
        { title: "Linux & macOS · Shell", command: installCommand },
      ].map(({ title, command }) => (
        <TerminalFrame
          key={title}
          title={title}
          aside={
            <span className="text-fd-muted-foreground/70">amd64 and arm64</span>
          }
          className="install-frame mb-3"
        >
          <div className="flex items-stretch">
            <pre className="m-0 min-w-0 flex-1 px-4 py-3.5 font-mono text-[0.84rem] leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere] sm:text-[0.9rem]">
              <code>
                <Tokens tokens={tokenizeLine(command, "bash")} />
              </code>
            </pre>
            <CopyButton
              text={command}
              label="Copy"
              className="term-bar flex shrink-0 items-center gap-1.5 border-l border-white/[0.06] px-3.5 text-xs font-medium transition-colors hover:bg-fd-primary hover:text-fd-primary-foreground focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-fd-primary"
            />
          </div>
        </TerminalFrame>
      ))}
      <p className="mt-3 flex flex-wrap items-center gap-x-5 gap-y-1 text-sm text-fd-muted-foreground">
        <a
          href={installScriptUrl}
          target="_blank"
          rel="noreferrer noopener"
          className="inline-flex items-center gap-1 underline-offset-4 hover:text-fd-foreground hover:underline"
        >
          View install script
          <ExternalLink className="size-3.5" aria-hidden="true" />
        </a>
      </p>
    </div>
  );
}
