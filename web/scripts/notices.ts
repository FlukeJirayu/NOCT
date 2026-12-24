// Writes licenses/THIRD-PARTY-NOTICES.txt: the license texts of everything inside the
// released binary. Run with `make notices`. Texts are copied from the installed components;
// a missing or unrecognised license stops the run.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { createBuilder } from 'vite';

const web = path.resolve(import.meta.dirname, '..');
const root = path.dirname(web);
process.chdir(web);

type Component = { name: string; version: string; license: string; texts: string[]; note?: string };

const LICENSE_FILE = /^(licen[cs]e|copying|notice|patents|third-party-licen[cs]e)([-.].*)?$/i;
const SOURCE_FILE = /\.(go|js|ts|css)$/;
// Vite's own license; the rest of its file covers the build tool, which is not shipped.
const VITE_TOOL_LICENSES = '\n# Licenses of bundled dependencies\n';

const read = (file: string) =>
	fs.readFileSync(file, 'utf8').replaceAll('\r\n', '\n').split(VITE_TOOL_LICENSES)[0].trimEnd();

const licenseFiles = (dir: string) =>
	fs
		.readdirSync(dir)
		.filter((f) => LICENSE_FILE.test(f) && !SOURCE_FILE.test(f))
		.sort()
		.map((f) => path.join(dir, f));

/** SPDX identifier from the wording of the component's main license file. */
function identify(name: string, files: string[]) {
	const main = files.find((f) => /^(licen[cs]e|copying)(\.(txt|md))?$/i.test(path.basename(f)));
	if (!main) throw new Error(`${name}: no license file`);
	const text = read(main).replace(/\s+/g, ' ');
	const bsd = text.includes('Redistributions in binary form must reproduce');
	const bsd3 = /neither the names? of/i.test(text);
	const found = Object.entries({
		'Apache-2.0': /Apache License,? Version 2\.0, January 2004/.test(text),
		'BSD-2-Clause': bsd && !bsd3,
		'BSD-3-Clause': bsd && bsd3,
		ISC: /Permission to use, copy, modify, and(\/or)? distribute this software for any purpose with or without fee/.test(
			text
		),
		MIT: text.includes(
			'Permission is hereby granted, free of charge, to any person obtaining a copy of this software'
		),
		'MPL-2.0': /Mozilla Public License,? version 2\.0/i.test(text),
		'OFL-1.1': /SIL OPEN FONT LICENSE Version 1\.1/i.test(text)
	}).flatMap(([id, match]) => (match ? [id] : []));
	if (!found.length || /GNU (\w+ )?GENERAL PUBLIC LICENSE/i.test(text))
		throw new Error(`${name}: check the license by hand: ${main}`);
	return found.join(' AND ');
}

const component = (name: string, version: string, files: string[]): Component => ({
	name,
	version,
	license: identify(name, files),
	texts: files.map(read)
});

/** Packages with code, CSS or fonts in the client bundle, plus all production dependencies. */
async function webComponents() {
	const files = new Set<string>();
	const require = createRequire(import.meta.url);
	const viteDir = path.dirname(require.resolve('vite/package.json'));
	// Helpers the build tools inject have virtual ids such as "\0vite/preload-helper.js".
	const injected: Record<string, string> = {
		vite: viteDir,
		rolldown: path.join(viteDir, '../rolldown')
	};

	const builder = await createBuilder({
		logLevel: 'error',
		plugins: [
			{
				name: 'collect-packages',
				generateBundle(_, bundle) {
					if (this.environment.name !== 'client') return; // the server build is not shipped
					for (const file of Object.values(bundle)) {
						const ids = file.type === 'chunk' ? file.moduleIds : file.originalFileNames;
						for (const id of ids) {
							const tool = id.startsWith('\0') && injected[id.slice(1).split('/')[0]];
							if (tool) files.add(path.join(tool, 'package.json'));
							else if (id.startsWith('\0'))
								throw new Error(`unknown virtual module ${id.slice(1)}`);
							else if (id.includes('node_modules')) files.add(path.resolve(id.split('?')[0]));
						}
					}
				}
			}
		]
	});
	await builder.buildApp();
	if (!files.size) throw new Error('the web build reported no packages');

	// Tailwind inlines CSS imports, so the bundle does not list them.
	// shortcut: only imports in src/**/*.css, follow nested ones if a CSS package imports another.
	for (const css of fs.globSync('src/**/*.css'))
		for (const [, name] of read(css).matchAll(/@import\s+['"]((?:@[^/'"]+\/)?[^./'"][^/'"]*)/g))
			files.add(path.resolve('node_modules', name, 'package.json'));

	const prod = JSON.parse(
		execFileSync('pnpm', ['licenses', 'list', '--prod', '--json'], { encoding: 'utf8' })
	) as Record<string, { paths: string[] }[]>;
	for (const { paths } of Object.values(prod).flat())
		for (const dir of paths) files.add(path.join(dir, 'package.json'));

	const found = new Map<string, Component>();
	for (const file of files) {
		let dir = path.dirname(fs.realpathSync(file));
		let pkg: { name?: string; version?: string; license?: string } = {};
		// Some packages have nested package.json files without a name.
		for (; ; dir = path.dirname(dir)) {
			if (path.basename(dir) === 'node_modules') throw new Error(`no package for ${file}`);
			const manifest = path.join(dir, 'package.json');
			if (fs.existsSync(manifest)) pkg = JSON.parse(read(manifest)) as typeof pkg;
			if (pkg.name && pkg.version) break;
		}
		const key = `${pkg.name}@${pkg.version}`;
		if (found.has(key)) continue;
		const entry = component(pkg.name, pkg.version, licenseFiles(dir));
		if (!pkg.license)
			entry.note = 'package.json declares no license; identified from its license file.';
		else if (!entry.license.split(' AND ').includes(pkg.license))
			throw new Error(`${key}: declares ${pkg.license}, license file says ${entry.license}`);
		if (pkg.name === 'tailwind-variants') {
			// Its README credits MIT-licensed work from these two projects but ships no license
			// text for them. The copies in upstream-licenses/ come from the projects' repositories.
			entry.note =
				'the package README credits "MIT-licensed work" from tailwind-merge\n(https://github.com/dcastil/tailwind-merge), clsx (listed here) and cnfast\n(https://github.com/aidenybai/cnfast). The licenses of tailwind-merge and cnfast follow the\npackage\'s own; they were copied from those repositories.';
			for (const name of ['tailwind-merge', 'cnfast'])
				entry.texts.push(read(path.join(import.meta.dirname, 'upstream-licenses', `${name}.txt`)));
		}
		found.set(key, entry);
	}
	return [...found.values()];
}

/** Modules linked into ./cmd/noct on any released platform, plus the Go standard library. */
function goComponents() {
	const go = (args: string[], env?: Record<string, string>) =>
		execFileSync('go', args, {
			cwd: root,
			encoding: 'utf8',
			env: { ...process.env, ...env }
		}).trim();

	const modules = new Map<string, { version: string; files: Set<string> }>();
	const format =
		'{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{$.Dir}}{{end}}{{end}}';
	// Keep in step with goos and goarch in .goreleaser.yaml.
	for (const GOOS of ['linux', 'darwin', 'windows'])
		for (const GOARCH of ['amd64', 'arm64']) {
			const env = { GOOS, GOARCH, CGO_ENABLED: '0' };
			const lines = go(['list', '-deps', '-tags', 'embed', '-f', format, './cmd/noct'], env);
			for (const line of lines.split('\n').filter(Boolean)) {
				const [name, version, moduleDir, packageDir] = line.split('\t');
				const entry = modules.get(name) ?? { version, files: new Set(licenseFiles(moduleDir)) };
				modules.set(name, entry);
				// A linked package may sit below a directory with a license of its own.
				for (let dir = packageDir; dir !== moduleDir; dir = path.dirname(dir))
					for (const file of licenseFiles(dir)) entry.files.add(file);
			}
		}

	const { Toolchain } = JSON.parse(go(['mod', 'edit', '-json'])) as { Toolchain: string };
	const goroot = go(['env', 'GOROOT']);
	const std = ['LICENSE', 'PATENTS'].map((f) => {
		// Homebrew keeps LICENSE one level above GOROOT.
		const file = [goroot, path.dirname(goroot)].map((d) => path.join(d, f)).find(fs.existsSync);
		if (!file) throw new Error(`Go standard library: no ${f} in ${goroot}`);
		return file;
	});
	return {
		std: component('Go standard library and runtime', Toolchain, std),
		modules: [...modules].map(([name, { version, files }]) => component(name, version, [...files]))
	};
}

const byName = (a: Component, b: Component) =>
	a.name < b.name ? -1 : a.name > b.name ? 1 : a.version < b.version ? -1 : 1;

const packages = (await webComponents()).sort(byName);
const { std, modules } = goComponents();
modules.sort(byName);

const rule = '='.repeat(80);
const line = (c: Component) => `- ${c.name} ${c.version} (${c.license})`;
const section = (c: Component) =>
	[
		`${rule}\n${c.name} ${c.version}\nLicense: ${c.license}${c.note ? `\nNote: ${c.note}` : ''}\n${rule}`,
		c.texts.join(`\n\n${'-'.repeat(80)}\n\n`)
	].join('\n\n');

fs.writeFileSync(
	path.join(root, 'licenses/THIRD-PARTY-NOTICES.txt'),
	[
		'Third-party software in Noct\n\nGenerated by `make notices`. Do not edit.',
		`Go: the standard library and ${modules.length} modules\n\n${[std, ...modules].map(line).join('\n')}`,
		`Web UI: ${packages.length} packages\n\n${packages.map(line).join('\n')}`,
		...[std, ...modules, ...packages].map(section)
	].join('\n\n') + '\n'
);
console.log(`${modules.length} Go modules, ${packages.length} web packages`);
