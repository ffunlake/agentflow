import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { StringDecoder } from "node:string_decoder";
import { z } from "zod";
import {
  emptySchema,
  responseSchema,
  serviceEventSchema,
  type ServiceEvent,
  type TerminalEvent,
} from "../src/protocol";

const MAX_LINE = 1024 * 1024;
export class JSONLines {
  private decoder = new StringDecoder("utf8");
  private pending = "";
  constructor(private receive: (message: unknown) => void) {}
  push(chunk: Buffer) {
    this.consume(this.decoder.write(chunk));
  }
  end() {
    this.consume(this.decoder.end());
    if (this.pending.trim()) throw new Error("服务返回不完整的 JSONL");
  }
  private consume(text: string) {
    this.pending += text;
    let newline: number;
    while ((newline = this.pending.indexOf("\n")) !== -1) {
      const line = this.pending.slice(0, newline);
      this.pending = this.pending.slice(newline + 1);
      if (Buffer.byteLength(line) > MAX_LINE)
        throw new Error("服务输出超出单行限制");
      if (!line.trim()) throw new Error("服务返回空 JSONL 行");
      this.receive(JSON.parse(line));
    }
    if (Buffer.byteLength(this.pending) > MAX_LINE)
      throw new Error("服务输出超出单行限制");
  }
}

type Pending = {
  resolve: (value: unknown) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout;
};
export class Host {
  readonly child: ChildProcessWithoutNullStreams;
  readonly ready: Promise<void>;
  private pending = new Map<string, Pending>();
  private sequence = 0;
  private failure: Error | null = null;
  private stopping = false;
  private stopPromise: Promise<void> | null = null;
  private exited: Promise<void>;
  private diagnostics = "";

  constructor(
    executable: string,
    private onEvent: (event: ServiceEvent) => void,
    private onFailure: (message: string) => void,
  ) {
    this.child = spawn(executable, [], {
      stdio: ["pipe", "pipe", "pipe"],
      windowsHide: true,
    });
    this.exited = new Promise((resolve) =>
      this.child.once("close", () => resolve()),
    );
    const lines = new JSONLines((message) => {
      const event = serviceEventSchema.safeParse(message);
      if (event.success) {
        this.onEvent(event.data);
        return;
      }
      const response = responseSchema.parse(message);
      const request = this.pending.get(response.id);
      if (!request) throw new Error("服务返回未知请求 ID");
      clearTimeout(request.timer);
      this.pending.delete(response.id);
      if ("error" in response)
        request.reject(
          new Error(`${response.error.code}: ${response.error.message}`),
        );
      else request.resolve(response.result);
    });
    this.child.stdout.on("data", (chunk: Buffer) => {
      try {
        lines.push(chunk);
      } catch (error) {
        this.fail(error);
      }
    });
    this.child.stdout.on("end", () => {
      try {
        lines.end();
      } catch (error) {
        this.fail(error);
      }
    });
    this.child.stderr.on("data", (chunk: Buffer) => {
      this.diagnostics = (this.diagnostics + chunk.toString()).slice(-8192);
    });
    this.child.on("error", (error) => this.fail(error));
    this.child.stdin.on("error", (error) => {
      if (!this.stopping) this.fail(error);
    });
    this.child.on("close", (code, signal) => {
      if (!this.stopping)
        this.fail(
          new Error(
            `终端服务已断开（${signal ?? code}）。进程状态未知。${this.diagnostics}`,
          ),
        );
      this.rejectPending(new Error("终端服务已关闭"));
    });
    this.ready = this.request(
      "host.hello",
      {},
      z.object({ protocolVersion: z.literal(1) }),
    ).then(() => undefined);
    // Startup may fail before the renderer asks for readiness.
    void this.ready.catch(() => undefined);
  }

  async request<T>(
    method: string,
    params: unknown,
    schema: z.ZodType<T>,
  ): Promise<T> {
    if (this.failure) throw this.failure;
    if (this.stopping && method !== "host.shutdown")
      throw new Error("终端服务正在关闭");
    if (this.pending.size >= 256) throw new Error("终端服务繁忙，请稍后重试");
    const id = `desktop-${++this.sequence}`;
    const line = JSON.stringify({ id, method, params }) + "\n";
    if (Buffer.byteLength(line) > MAX_LINE) throw new Error("请求超出单行限制");
    const value = await new Promise<unknown>((resolve, reject) => {
      const timer = setTimeout(
        () => {
          this.fail(new Error(`${method} 超时，操作结果未知；服务已断开`));
        },
        method === "role.start" || method === "role.fresh" ? 45000 : 10000,
      );
      this.pending.set(id, { resolve, reject, timer });
      this.child.stdin.write(line, (error) => {
        if (error) {
          clearTimeout(timer);
          this.pending.delete(id);
          reject(error);
        }
      });
    });
    try {
      return schema.parse(value);
    } catch (error) {
      this.fail(error);
      throw error;
    }
  }

  stop(): Promise<void> {
    if (!this.stopPromise) this.stopPromise = this.shutdown();
    return this.stopPromise;
  }
  private async shutdown() {
    this.stopping = true;
    let confirmed = false;
    const shutdown = this.request("host.shutdown", {}, emptySchema)
      .then(() => {
        confirmed = true;
      })
      .catch(() => undefined);
    await Promise.race([shutdown, this.exited, delay(2500)]);
    this.child.stdin.end();
    if (await this.waitForExit(1500)) {
      if (!confirmed)
        throw new Error("服务已退出，但终端回收未确认；不能启动替代会话");
      return;
    }
    this.child.kill("SIGTERM");
    if (!(await this.waitForExit(1500))) {
      this.child.kill("SIGKILL");
      await this.waitForExit(1000);
    }
    throw new Error("终端服务停止超时；PTY 回收状态未知");
  }
  private async waitForExit(timeout: number) {
    return Promise.race([
      this.exited.then(() => true),
      delay(timeout).then(() => false),
    ]);
  }
  private rejectPending(error: Error) {
    for (const request of this.pending.values()) {
      clearTimeout(request.timer);
      request.reject(error);
    }
    this.pending.clear();
  }
  private fail(error: unknown) {
    if (this.failure) return;
    this.failure = error instanceof Error ? error : new Error(String(error));
    this.rejectPending(this.failure);
    if (!this.stopping) this.onFailure(this.failure.message);
    this.child.stdin.end();
  }
}
function delay(ms: number) {
  return new Promise<void>((resolve) => {
    const timer = setTimeout(resolve, ms);
    timer.unref();
  });
}

export class StartupEvents {
  private output: Extract<TerminalEvent, { event: "terminal.output" }>[] = [];
  private bytes = 0;
  private truncated = false;
  private exit: Extract<TerminalEvent, { event: "terminal.exit" }> | null =
    null;
  push(event: TerminalEvent) {
    if (event.event === "terminal.exit") {
      this.exit = event;
      return;
    }
    if (this.exit) throw new Error("exit 后收到终端输出");
    this.output.push(event);
    this.bytes += Buffer.byteLength(event.params.data);
    while (this.bytes > 256 * 1024 && this.output.length) {
      const dropped = this.output.shift();
      if (dropped) this.bytes -= Buffer.byteLength(dropped.params.data);
      this.truncated = true;
    }
  }
  drain(): TerminalEvent[] {
    const result: TerminalEvent[] = [];
    const sample = this.output[0] ?? this.exit;
    if (this.truncated && sample)
      result.push({
        event: "terminal.output",
        params: {
          terminalId: sample.params.terminalId,
          data: "\r\n[启动输出已截断]\r\n",
        },
      });
    result.push(...this.output);
    if (this.exit) result.push(this.exit);
    this.output = [];
    this.bytes = 0;
    this.exit = null;
    this.truncated = false;
    return result;
  }
}
