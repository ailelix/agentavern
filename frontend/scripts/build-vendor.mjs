import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { rolldown } from 'rolldown';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');
const nodeModules = path.join(rootDir, 'node_modules');
const outDir = path.join(rootDir, 'public', 'compat', 'vendor');

fs.mkdirSync(outDir, { recursive: true });

function copyFile(src, destName) {
	fs.copyFileSync(src, path.join(outDir, destName));
}

// Direct browser-ready assets + licenses
copyFile(path.join(nodeModules, 'jquery', 'dist', 'jquery.min.js'), 'jquery.min.js');
copyFile(path.join(nodeModules, 'jquery', 'LICENSE.txt'), 'jquery.LICENSE.txt');

copyFile(path.join(nodeModules, 'lodash', 'lodash.min.js'), 'lodash.min.js');
copyFile(path.join(nodeModules, 'lodash', 'LICENSE'), 'lodash.LICENSE');

copyFile(path.join(nodeModules, 'toastr', 'build', 'toastr.min.js'), 'toastr.min.js');
copyFile(path.join(nodeModules, 'toastr', 'build', 'toastr.min.css'), 'toastr.min.css');
// toastr's npm tarball embeds its MIT notice in README.md rather than a standalone LICENSE file.
fs.writeFileSync(
	path.join(outDir, 'toastr.LICENSE'),
	'toastr (https://github.com/CodeSeven/toastr)\nCopyright (c) 2012-2015 John Papa, Hans Fjällemark, Tim Ferrell\nLicensed under the MIT License (http://www.opensource.org/licenses/mit-license.php)\n',
	'utf8'
);

copyFile(path.join(nodeModules, 'yaml', 'LICENSE'), 'yaml.LICENSE');
copyFile(path.join(nodeModules, 'zod', 'LICENSE'), 'zod.LICENSE');

copyFile(
	path.join(nodeModules, 'vue', 'dist', 'vue.runtime.global.prod.js'),
	'vue.runtime.global.prod.js'
);
copyFile(path.join(nodeModules, 'vue', 'LICENSE'), 'vue.LICENSE');

copyFile(
	path.join(nodeModules, 'vue-router', 'dist', 'vue-router.global.prod.js'),
	'vue-router.global.prod.js'
);
copyFile(path.join(nodeModules, 'vue-router', 'LICENSE'), 'vue-router.LICENSE');

async function bundleIIFE(entryCode, globalName, outFile) {
	const tmpEntry = path.join(outDir, `.__entry_${globalName}.js`);
	fs.writeFileSync(tmpEntry, entryCode, 'utf8');
	try {
		const build = await rolldown({
			input: tmpEntry,
			// Vendor bundles are plain JS from node_modules; don't pick up the app's
			// tsconfig (it extends "$app/tsconfig", which only resolves after
			// `svelte-kit sync`, so a fresh `npm install` would break the build).
			tsconfig: false
		});
		await build.write({
			file: path.join(outDir, outFile),
			format: 'iife',
			name: globalName,
			minify: true
		});
		await build.close();
	} finally {
		fs.rmSync(tmpEntry, { force: true });
	}
}

await bundleIIFE(
	`import * as YAML from ${JSON.stringify(path.join(nodeModules, 'yaml', 'browser', 'index.js'))};
export default YAML;
if (typeof window !== 'undefined') window.YAML = YAML;
`,
	'YAML',
	'yaml.min.js'
);

await bundleIIFE(
	`import * as zod from ${JSON.stringify(path.join(nodeModules, 'zod', 'index.js'))};
export default zod;
if (typeof window !== 'undefined') { window.z = zod; window.zod = zod; }
`,
	'z',
	'zod.min.js'
);

console.log('Built compat vendor bundles in', outDir);
