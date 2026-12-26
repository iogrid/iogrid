import { execFileSync } from "node:child_process";
import { sign } from "node:crypto";
import { readFileSync } from "node:fs";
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
      data: { pairing_token: token, csr_pem: this.csr, display_name: this.name },
    });
    if (answer.ok()) this.id = (await answer.json()).provider_id;
    return answer.status();
  }

  /** The running program reports in with the key it paired with. */
  async reportIn(facts: object = { supported_types: ["BANDWIDTH"] }): Promise<void> {
    expect(await this.reports(facts)).toBe(200);
  }

  /** The same; returns the HTTP status. */
  async reports(facts: object): Promise<number> {
    const credential = sign(
      "sha256",
      Buffer.from(`iogrid-provider-token:v1:${this.id}`),
      readFileSync(this.keyFile),
    ).toString("hex");
    const report = await this.request.post(
      `${PROVIDERS}/api/v1/providers/${this.id}/capabilities`,
      {
        headers: { authorization: `Bearer iogridp1.${this.id}.${credential}` },
        data: facts,
      },
    );
    return report.status();
  }
}
