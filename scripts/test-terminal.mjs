import {test} from "node:test";
import assert from "node:assert/strict";
import {patchTerminal} from "./frontend-terminal.mjs";

const fixture = [
  "    let currentOtp: string | null = null;",
  "    const connect = (otp: string | null) => {",
  '      params.set("2fa_code", otp);',
  "      ws = socket;",
  "    };",
  "        // Reuse the verified code",
  "        connect(twoFaEnabled ? currentOtp : null);",
  "currentOtp = otpBuffer;",
  "connect(currentOtp);",
  "disposed = true;",
].join("\n");

test("terminal patch uses a one-shot preparation, no cached OTP on resume", () => {
  const patched = patchTerminal(fixture);
  assert.equal(patchTerminal(patched),patched);
  assert.doesNotMatch(patched,/currentOtp|2fa_code/);
  assert.match(patched,/if \(requestID\) \{\s*params.set\("request_id", requestID\);\s*\} else \{\s*try \{\s*const response = await fetch/);
  assert.match(patched,/method: "POST", credentials: "same-origin", redirect: "error"/);
  assert.match(patched,/"X-2FA-Code": otp/);
  assert.match(patched,/params.set\("prepare_id", id\)/);
  assert.match(patched,/if \(disposed\) return;\s*const socket = new WebSocket/);
  assert.match(patched,/terminalLifetime.abort\(\)/);
});
test("unknown upstream handshake fails the build", () => {
  assert.throws(()=>patchTerminal(fixture.replace("2fa_code","renamed")));
  assert.throws(()=>patchTerminal(fixture.replace("disposed = true;","")));
});
