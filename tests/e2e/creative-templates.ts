import {execFileSync} from 'node:child_process';

let html: string;
export function creativeTemplates(): string {
  return html ??= execFileSync('go', ['run','-mod=vendor','tests/e2e/creative-templates.go'], {encoding:'utf8'});
}
