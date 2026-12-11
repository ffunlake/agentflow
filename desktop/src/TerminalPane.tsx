import { useEffect, useRef, useState } from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { isTerminalResponse, type OpenResult } from "./protocol";

export function TerminalView({
  session,
  visible,
  disconnected,
  onExit,
  inputBlocked = false,
}: {
  session: OpenResult;
  visible: boolean;
  disconnected: boolean;
  onExit: (id: string, code: number) => void;
  inputBlocked?: boolean;
}) {
  const container = useRef<HTMLDivElement>(null);
  const terminal = useRef<Terminal | null>(null);
  const [error, setError] = useState("");
  const blocked = useRef(inputBlocked);
  blocked.current = inputBlocked;
  useEffect(() => {
    if (!container.current) return;
    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: '"SFMono-Regular", Menlo, Monaco, monospace',
      lineHeight: 1.25,
      scrollback: 5000,
      allowProposedApi: false,
      theme: {
        background: "#20252b",
        foreground: "#e2e6eb",
        cursor: "#b5cfe0",
        selectionBackground: "#47617a88",
        black: "#20252b",
        red: "#ed9999",
        green: "#a4c7ad",
        yellow: "#dac28c",
        blue: "#99badc",
        magenta: "#c5abd8",
        cyan: "#9bcbd0",
        white: "#dce0e6",
        brightBlack: "#89919e",
      },
    });
    term.options.screenReaderMode = true;
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(container.current);
    terminal.current = term;
    let stopped = false;
    let manualInput = false;
    const markManualInput = (event: Event) => {
      manualInput = true;
      queueMicrotask(() => {
        manualInput = false;
      });
      if (blocked.current) {
        event.preventDefault();
        event.stopImmediatePropagation();
      }
    };
    const inputEvents = [
      "keydown",
      "keypress",
      "keyup",
      "paste",
      "beforeinput",
      "input",
      "compositionstart",
      "compositionupdate",
      "compositionend",
    ];
    for (const name of inputEvents)
      container.current.addEventListener(name, markManualInput, true);
    const element = container.current;
    term.attachCustomKeyEventHandler(() => {
      manualInput = true;
      queueMicrotask(() => {
        manualInput = false;
      });
      return !blocked.current;
    });
    let input = Promise.resolve();
    const unsubscribe = window.agentflow.onTerminalEvent(
      session.terminalId,
      (event) => {
        if (event.event === "terminal.output") term.write(event.params.data);
        else {
          stopped = true;
          term.options.disableStdin = true;
          onExit(session.terminalId, event.params.exitCode);
        }
      },
    );
    const data = term.onData((value) => {
      if (stopped) return;
      const response = !manualInput && isTerminalResponse(value);
      if (blocked.current && !response) return;
      input = input
        .then(() =>
          (response
            ? window.agentflow.respondTerminal
            : window.agentflow.writeTerminal)({
            terminalId: session.terminalId,
            data: value,
          }),
        )
        .catch((reason) => {
          setError(String(reason));
        });
    });
    const resize = term.onResize((size) => {
      if (!stopped)
        void window.agentflow
          .resizeTerminal({
            terminalId: session.terminalId,
            cols: size.cols,
            rows: size.rows,
          })
          .catch((reason) => {
            setError(String(reason));
          });
    });
    let frame = 0;
    const observer = new ResizeObserver(() => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        if (!container.current?.clientWidth || !container.current.clientHeight)
          return;
        const proposed = fit.proposeDimensions();
        if (proposed)
          term.resize(
            Math.min(500, Math.max(2, proposed.cols)),
            Math.min(300, Math.max(1, proposed.rows)),
          );
      });
    });
    observer.observe(container.current);
    return () => {
      stopped = true;
      cancelAnimationFrame(frame);
      observer.disconnect();
      for (const name of inputEvents)
        element.removeEventListener(name, markManualInput, true);
      data.dispose();
      resize.dispose();
      unsubscribe();
      term.dispose();
      terminal.current = null;
    };
  }, [session.terminalId, onExit]);
  useEffect(() => {
    if (terminal.current) terminal.current.options.disableStdin = disconnected;
  }, [disconnected]);
  return (
    <>
      <div
        className="terminal-content"
        ref={container}
        aria-label="终端内容"
        aria-hidden={!visible}
      />
      {inputBlocked && (
        <div className="terminal-input-guard" role="status">
          工作角色正在处理自动任务，普通键入与粘贴已禁用；终端查询应答保持连接。
        </div>
      )}
      {error && (
        <div className="terminal-error" role="alert">
          {error}
        </div>
      )}
    </>
  );
}
