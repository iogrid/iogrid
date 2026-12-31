import { execFileSync } from "node:child_process";
import { sign } from "node:crypto";
import { readFileSync } from "node:fs";
import { connect, type ClientHttp2Session, type ClientHttp2Stream } from "node:http2";
import { expect, type APIRequestContext } from "@playwright/test";

/** The real providers-svc that tests/e2e/with-backend.sh starts. */
export const PROVIDERS = process.env.PROVIDERS_SVC_URL;

/** Does over HTTP what the installed program does, with a key of its own. */
export class Machine {
  id = "";
  private readonly csr: string;

  constructor(
    private readonly request: APIRequestContext,
    private readonly name: string,
    private readonly keyFile: string,
    /** The mark of its hardware, which stays when it is set up again. */
    private readonly mark?: string,
  ) {
    this.csr = execFileSync(
      "openssl",
      [
        "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
        "-nodes", "-keyout", keyFile, "-subj", "/CN=test-machine",
      ],
      { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] },
    );
  }

  /** What `iogridd pair` asks for; returns the HTTP status. */
  async pair(token: string): Promise<number> {
    const answer = await this.request.post(`${PROVIDERS}/api/v1/providers/pair`, {
      data: { pairing_token: token, csr_pem: this.csr, display_name: this.name, computer_mark: this.mark },
    });
    if (answer.ok()) this.id = (await answer.json()).provider_id;
    return answer.status();
  }

  /** The running program reports in with the key it paired with. */
  async reportIn(facts: object = { supported_types: ["BANDWIDTH"] }): Promise<void> {
    expect(await this.reports(facts)).toBe(200);
  }

  private authorization(): string {
    const credential = sign(
      "sha256",
      Buffer.from(`iogrid-provider-token:v1:${this.id}`),
      readFileSync(this.keyFile),
    ).toString("hex");
    return `Bearer iogridp1.${this.id}.${credential}`;
  }

  /** The stream of its heartbeats, which the program holds open. */
  heartbeats(): Heartbeats {
    return new Heartbeats(this.id, this.authorization());
  }

  /** The same; returns the HTTP status. */
  async reports(facts: object): Promise<number> {
    const report = await this.request.post(
      `${PROVIDERS}/api/v1/providers/${this.id}/capabilities`,
      {
        headers: { authorization: this.authorization() },
        data: facts,
      },
    );
    return report.status();
  }
}

/** SchedulerState of providers/v1/scheduling.proto. */
export const ACTIVE = 1;
/** What the programs until 0.1.7 send while they are paused, on the website or at the machine. */
export const PAUSED = 0;

/** StreamHeartbeats of providers-svc, as the program speaks it: gRPC over HTTP/2. */
export class Heartbeats {
  private readonly session: ClientHttp2Session;
  private readonly stream: ClientHttp2Stream;
  private sequence = 0;
  private heard = Buffer.alloc(0);

  constructor(private readonly id: string, authorization: string) {
    this.session = connect(PROVIDERS!);
    this.stream = this.session.request({
      ":method": "POST",
      ":path": "/iogrid.providers.v1.SchedulingService/StreamHeartbeats",
      "content-type": "application/grpc",
      te: "trailers",
      authorization,
    });
    this.stream.on("data", (part: Buffer) => {
      this.heard = Buffer.concat([this.heard, part]);
    });
  }

  /** One heartbeat with this state; returns whether it is told that the website has paused it. */
  async beat(state: number): Promise<boolean> {
    const id = Buffer.concat([Buffer.from([0x0a, this.id.length]), Buffer.from(this.id)]);
    const message = Buffer.concat([
      Buffer.from([0x0a, id.length]), id, // provider_id
      Buffer.from(state ? [0x10, state] : []), // state
      Buffer.from([0x20, ++this.sequence]),
    ]);
    const head = Buffer.alloc(5);
    head.writeUInt32BE(message.length, 1);
    this.stream.write(Buffer.concat([head, message]));
    const whole = () => this.heard.length >= 5 && this.heard.length >= 5 + this.heard.readUInt32BE(1);
    await expect.poll(whole, { message: "an answer to the heartbeat" }).toBe(true);
    const end = 5 + this.heard.readUInt32BE(1);
    const answer = this.heard.subarray(5, end);
    this.heard = this.heard.subarray(end);
    return answer.includes(Buffer.from([0x10, 0x01])); // operations_pause
  }

  end(): void {
    this.stream.end();
    this.session.close();
  }
}
