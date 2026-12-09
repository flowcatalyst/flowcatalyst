import { describe, it } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import * as filesign from "../src/filesign/index.js";

const __dirname = path.dirname(fileURLToPath(import.meta.url));

describe("filesign fc-file-sig/v1 conformance vectors", () => {
	const raw = fs.readFileSync(
		path.join(__dirname, "fixtures", "filesign", "fcsig-v1.json"),
		"utf8",
	);
	const vector = JSON.parse(raw) as {
		jwks: { keys: Array<Record<string, unknown>> };
		cases: Array<{
			name: string;
			policy: filesign.FileSignPolicy;
			expectedIssuer?: string;
			expectedClientId?: string;
			expectedPurpose?: string;
			envelope: unknown;
			files: Record<string, string>;
			expect: string;
			expectHybrid?: boolean;
		}>;
	};
	const ks = filesign.KeySet.parseJwks(vector.jwks);

	for (const tc of vector.cases) {
		it(tc.name, async () => {
			const envBytes = Buffer.from(JSON.stringify(tc.envelope), "utf8");
			const decoded = new Map<string, Buffer>();
			for (const [p, b64] of Object.entries(tc.files)) {
				decoded.set(p, Buffer.from(b64, "base64"));
			}
			let got = "valid";
			let hybrid = false;
			try {
				const vm = await filesign.verifyFiles(
					ks,
					envBytes,
					(p) => {
						const b = decoded.get(p);
						if (!b) throw new Error(`missing ${p}`);
						return b;
					},
					{
						policy: tc.policy,
						expectedIssuer: tc.expectedIssuer,
						expectedClientId: tc.expectedClientId,
						expectedPurpose: tc.expectedPurpose,
					},
				);
				hybrid = vm.hybrid;
			} catch (err) {
				assert.ok(err instanceof filesign.FileSignError, `unexpected error: ${String(err)}`);
				got = err.reason;
			}
			assert.equal(got, tc.expect);
			if (got === "valid") {
				assert.equal(hybrid, Boolean(tc.expectHybrid));
			}
		});
	}

	it("signs and verifies a hybrid EdDSA + ML-DSA-65 manifest round-trip", async () => {
		const ed = filesign.generateEd25519Key("ts-ed-1");
		const pq = filesign.generateMlDsa65Key("ts-pq-1");
		const ks2 = new filesign.KeySet([
			{ kid: ed.kid, alg: ed.alg, key: ed.publicKey },
			{ kid: pq.kid, alg: pq.alg, key: pq.publicKey },
		]);
		const payload = Buffer.from("col1,col2\n1,2\n", "utf8");
		const d = await filesign.digestStream("export.csv", payload, "text/csv");
		const { bytes } = filesign.signDigests([ed, pq], [d], {
			issuer: "https://ts-app.example.test",
			clientId: "clt_TS",
			purpose: "export.csv",
		});
		const vm = await filesign.verifyFile(ks2, bytes, payload, {
			policy: "hybrid",
			expectedIssuer: "https://ts-app.example.test",
			expectedClientId: "clt_TS",
			expectedPurpose: "export.csv",
		});
		assert.equal(vm.hybrid, true);
		assert.equal(vm.signatures.length, 2);
	});
});
