import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const check = process.argv.includes('--check');
const output = check ? fs.mkdtempSync(path.join(os.tmpdir(), 'stuhelper-community-generate-')) : 'sdk';
try {
  fs.mkdirSync(output, { recursive: true });
  const contract = 'contracts/community.openapi.json';
  const goOut = path.join(output, 'community.gen.go');
  const tsOut = path.join(output, 'community.gen.ts');
  execFileSync(
    'go',
    ['run', 'github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.0', '-config', 'scripts/codegen.yaml', '-o', goOut, contract],
    {
      stdio: 'inherit',
      env: { ...process.env, GOWORK: 'off' },
    },
  );
  execFileSync('pnpm', ['exec', 'openapi-typescript', contract, '-o', tsOut], { stdio: 'inherit' });
  if (check) {
    for (const generated of [goOut, tsOut]) {
      const expected = path.join('sdk', path.basename(generated));
      assert(fs.readFileSync(expected).equals(fs.readFileSync(generated)), `Generated SDK differs: ${expected}. Run make generate.`);
    }
  }
} finally {
  if (check) fs.rmSync(output, { recursive: true, force: true });
}
