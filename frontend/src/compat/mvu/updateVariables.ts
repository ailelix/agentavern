/**
 * Ported from MagicalAstrogy/MagVarUpdate (branch `beta`, commit d8c59bf).
 * Original source: src/function/update_variables.ts
 * License: MIT (Copyright (c) 2025 MagicalAstrogy & StageDog.)
 */

import {
	cleanUpMetadata,
	generateSchema,
	getSchemaForPath,
	reconcileAndApplySchema
} from './schema.ts';
import {
	cleanStructuredUpdate,
	findUpdateMarkupBlocks,
	isJsonPatch,
	scanUpdateMarkup,
	type JsonPatchOperation
} from './structuredUpdate.ts';
import {
	isArraySchema,
	isObjectSchema,
	isValueWithDescription,
	MVU_EVENTS,
	type Command,
	type CommandNames,
	type MvuData,
	type MvuEmitFn,
	type TemplateType
} from './types.ts';
import {
	deepClone,
	getPath,
	hasPath,
	isDate,
	isEqual,
	isObjectLike,
	isPlainObject,
	mergeDeep,
	parseJson5,
	parseStructuredString,
	parseYamlQuotedString,
	parseYamlScalar,
	safeEvalMath,
	setPath,
	toPath,
	trimQuotesAndBackslashes,
	unsetPath
} from './utils.ts';

export { trimQuotesAndBackslashes };

export interface UpdateVariablesOptions {
	emit?: MvuEmitFn;
	substituteMacros?: (text: string) => string;
	errors?: string[];
}

function isNullOrWhiteSpace(str: string): boolean {
	return str == null || str.trim().length === 0;
}

function pathSegmentsToLodashPath(pathSegments: string[]): string {
	return pathSegments
		.map((segment) => `["${segment.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"]`)
		.join('');
}

function jsonPatchPathToCommandPath(path: string | undefined): string {
	if (!path) return '';
	const pathWithoutRoot = path.startsWith('/') ? path.substring(1) : path;
	const pathSegments = pathWithoutRoot
		.split('/')
		.map((segment) => segment.replace(/~1/g, '/').replace(/~0/g, '~'));
	return pathSegmentsToLodashPath(pathSegments);
}

/**
 * Applies a template to a newly assigned value; explicit fields in `value` override `template`.
 */
export function applyTemplate(
	value: unknown,
	template: TemplateType | undefined,
	strictArrayCast = false,
	arrayMergeConcat = true
): unknown {
	if (!template) {
		return value;
	}

	const valueIsObject = isObjectLike(value) && !Array.isArray(value) && !isDate(value);
	const valueIsArray = Array.isArray(value);
	const templateIsArray = Array.isArray(template);

	if (valueIsObject && !templateIsArray) {
		return mergeDeep({}, template, value);
	}
	if (valueIsArray && templateIsArray) {
		if (arrayMergeConcat) return value.concat(template);
		return mergeDeep([], template, value);
	}
	if (
		((valueIsObject || valueIsArray) && templateIsArray !== valueIsArray) ||
		(!valueIsObject && !valueIsArray && isObjectLike(template) && !Array.isArray(template))
	) {
		console.error(
			`Template type mismatch: template is ${templateIsArray ? 'array' : 'object'}, but value is ${valueIsArray ? 'array' : 'object'}. Skipping template merge.`
		);
		return value;
	}
	if (!valueIsObject && !valueIsArray && templateIsArray) {
		if (strictArrayCast) return value;
		if (arrayMergeConcat) return [value].concat(template);
		return mergeDeep([], template, [value]);
	}
	return value;
}

/**
 * Parses a command argument literal as boolean/null/undefined, JSON, relaxed JSON5
 * data literal, YAML single-quoted string, safe arithmetic expression, or plain string.
 */
export function parseCommandValue(valStr: string): unknown {
	if (typeof valStr !== 'string') return valStr;
	const trimmed = valStr.trim();

	if (trimmed === 'true') return true;
	if (trimmed === 'false') return false;
	if (trimmed === 'null') return null;
	if (trimmed === 'undefined') return undefined;

	try {
		return JSON.parse(trimmed);
	} catch {
		if (
			(trimmed.startsWith('{') && trimmed.endsWith('}')) ||
			(trimmed.startsWith('[') && trimmed.endsWith(']'))
		) {
			try {
				const result = parseJson5(trimmed);
				if (isObjectLike(result) || Array.isArray(result)) {
					return result;
				}
			} catch {
				// Fall through to string/math parsing
			}
		}
	}

	if (trimmed.startsWith("'") && trimmed.endsWith("'")) {
		try {
			return parseYamlQuotedString(trimmed);
		} catch {
			// Fall through
		}
	}

	const mathResult = safeEvalMath(trimmed);
	if (mathResult !== null) {
		return mathResult;
	}

	try {
		return parseYamlScalar(trimmed);
	} catch {
		// Fall through
	}

	return trimQuotesAndBackslashes(valStr);
}

function extractJsonPatch(patch: JsonPatchOperation[]): Command[] {
	const translatedCommands: Command[] = [];

	for (const op of patch) {
		const path = jsonPatchPathToCommandPath(op.path ?? op.to);
		switch (op.op) {
			case 'replace':
				translatedCommands.push({
					type: 'set',
					full_match: JSON.stringify(op),
					args: [path, JSON.stringify(op.value)],
					reason: 'json_patch'
				});
				break;
			case 'delta':
				translatedCommands.push({
					type: 'add',
					full_match: JSON.stringify(op),
					args: [path, JSON.stringify(op.value)],
					reason: 'json_patch'
				});
				break;
			case 'insert':
			case 'add': {
				const pathParts = toPath(path);
				const lastPart = pathParts[pathParts.length - 1] ?? '';
				const containerPath = pathSegmentsToLodashPath(pathParts.slice(0, -1));
				const keyOrIndexArg = /^\d+$/.test(lastPart) ? lastPart : JSON.stringify(lastPart);
				translatedCommands.push({
					type: 'insert',
					full_match: JSON.stringify(op),
					args: [containerPath, keyOrIndexArg, JSON.stringify(op.value)],
					reason: 'json_patch'
				});
				break;
			}
			case 'remove':
				translatedCommands.push({
					type: 'delete',
					full_match: JSON.stringify(op),
					args: [path],
					reason: 'json_patch'
				});
				break;
			case 'move':
				translatedCommands.push({
					type: 'move',
					full_match: JSON.stringify(op),
					args: [jsonPatchPathToCommandPath(op.from), path],
					reason: 'json_patch'
				});
				break;
		}
	}
	return translatedCommands;
}

function findMatchingCloseParen(str: string, startPos: number): number {
	let parenCount = 1;
	let inQuote = false;
	let quoteChar = '';

	for (let i = startPos; i < str.length; i++) {
		const char = str[i];
		const prevChar = i > 0 ? str[i - 1] : '';

		if ((char === '"' || char === "'" || char === '`') && prevChar !== '\\') {
			if (!inQuote) {
				inQuote = true;
				quoteChar = char;
			} else if (char === quoteChar) {
				inQuote = false;
			}
		}

		if (!inQuote) {
			if (char === '(') {
				parenCount++;
			} else if (char === ')') {
				parenCount--;
				if (parenCount === 0) {
					return i;
				}
			}
		}
	}

	return -1;
}

export function parseParameters(paramsString: string): string[] {
	const params: string[] = [];
	let currentParam = '';
	let inQuote = false;
	let quoteChar = '';
	let bracketCount = 0;
	let braceCount = 0;
	let parenCount = 0;

	for (let i = 0; i < paramsString.length; i++) {
		const char = paramsString[i];

		if (
			(char === '"' || char === "'" || char === '`') &&
			(i === 0 || paramsString[i - 1] !== '\\')
		) {
			if (!inQuote) {
				inQuote = true;
				quoteChar = char;
			} else if (char === quoteChar) {
				inQuote = false;
			}
		}

		if (!inQuote) {
			if (char === '(') parenCount++;
			if (char === ')') parenCount--;
			if (char === '[') bracketCount++;
			if (char === ']') bracketCount--;
			if (char === '{') braceCount++;
			if (char === '}') braceCount--;
		}

		if (char === ',' && !inQuote && parenCount === 0 && bracketCount === 0 && braceCount === 0) {
			params.push(currentParam.trim());
			currentParam = '';
			continue;
		}

		currentParam += char;
	}

	if (currentParam.trim()) {
		params.push(currentParam.trim());
	}

	return params;
}

export function pathFix(path: string): string {
	if (!path) return path;

	const fixedBrackets = path.replace(/\[([^\]]*)\]/g, (_match, rawInner: string) => {
		let inner = rawInner.trim();
		if (!inner) {
			return '[]';
		}

		let wasQuoted = false;
		const first = inner[0];
		const last = inner[inner.length - 1];

		if (inner.length >= 2 && (first === '"' || first === "'") && first === last) {
			wasQuoted = true;
			inner = inner.slice(1, -1);
		}

		const isPureDigits = /^\d+$/.test(inner);
		const hasWhitespace = /\s/.test(inner);

		if (isPureDigits) {
			if (!wasQuoted) {
				return `[${inner}]`;
			}
			const escaped = inner.replace(/"/g, '\\"');
			return `["${escaped}"]`;
		}

		if (hasWhitespace) {
			const escaped = inner.replace(/"/g, '\\"');
			return `["${escaped}"]`;
		}
		return `[${inner}]`;
	});

	const fixedDots = fixedBrackets.replace(
		/(^|\.)(["'])([^"']*)\2(?=\.|\[|$)/g,
		(_match, prefix: string, _quote: string, name: string) => {
			const hasWhitespace = /\s/.test(name);
			const hasSpecial = /[.[\]]/.test(name);

			if (!hasWhitespace && !hasSpecial) {
				return prefix + name;
			}
			const escaped = name.replace(/"/g, '\\"');
			if (prefix === '.') {
				return `["${escaped}"]`;
			}
			return `${prefix}["${escaped}"]`;
		}
	);

	return fixedDots;
}

/**
 * Extracts `<JSONPatch>` blocks and `_.set/insert/assign/remove/unset/delete/add`
 * commands from text, masking thinking/reasoning tags and patch data blocks.
 */
export function extractCommands(inputText: string): Command[] {
	const results: Array<Command & { $index: number }> = [];

	for (const block of findUpdateMarkupBlocks(inputText, 'patch')) {
		if (!block.closed || block.discarded) continue;
		const raw = cleanStructuredUpdate(inputText.slice(block.contentStart, block.contentEnd));
		try {
			const patch = parseStructuredString(raw);
			if (isJsonPatch(patch)) {
				for (const command of extractJsonPatch(patch)) {
					results.push({ $index: block.start, ...command });
				}
			}
		} catch {
			// Skip unparseable patch blocks
		}
	}

	const legacyChars = scanUpdateMarkup(inputText).visible.split('');
	for (const block of findUpdateMarkupBlocks(inputText, 'patch')) {
		legacyChars.fill(' ', block.start, block.end);
	}
	const legacyText = legacyChars.join('');

	let i = 0;
	while (i < inputText.length) {
		const setMatch = legacyText
			.substring(i)
			.match(/_\.(set|insert|assign|remove|unset|delete|add)\(/);
		if (!setMatch || setMatch.index === undefined) {
			break;
		}

		const commandType = setMatch[1] as CommandNames;
		const setStart = i + setMatch.index;
		const openParen = setStart + setMatch[0].length;

		const closeParen = findMatchingCloseParen(inputText, openParen);
		if (closeParen === -1) {
			i = openParen;
			continue;
		}

		let endPos = closeParen + 1;
		if (endPos >= inputText.length || inputText[endPos] !== ';') {
			i = closeParen + 1;
			continue;
		}
		endPos++;

		let comment = '';
		const potentialComment = inputText.substring(endPos).match(/^\s*\/\/(.*)/);
		if (potentialComment) {
			comment = potentialComment[1].trim();
			endPos += potentialComment[0].length;
		}

		const fullMatch = inputText.substring(setStart, endPos);
		const paramsString = inputText.substring(openParen, closeParen);
		const params = parseParameters(paramsString);

		let isValid = false;
		if (commandType === 'set' && params.length >= 2) isValid = true;
		else if (commandType === 'assign' && params.length >= 2) isValid = true;
		else if (commandType === 'insert' && params.length >= 2) isValid = true;
		else if (commandType === 'remove' && params.length >= 1) isValid = true;
		else if (commandType === 'unset' && params.length >= 1) isValid = true;
		else if (commandType === 'delete' && params.length >= 1) isValid = true;
		else if (commandType === 'add' && params.length === 2) isValid = true;

		if (isValid) {
			results.push({
				$index: setStart,
				type: commandType,
				full_match: fullMatch,
				args: params,
				reason: comment
			});
		}

		i = endPos;
	}

	return results
		.sort((a, b) => a.$index - b.$index)
		.map(({ $index: _index, ...command }) => command);
}

function pathFixPass(commands: Command[]): void {
	for (const command of commands) {
		if (command.reason === 'json_patch') continue;
		command.args[0] = pathFix(trimQuotesAndBackslashes(command.args[0]));
	}
}

function formatDisplayString(oldValue: unknown, newValue: unknown, reasonStr: string): string {
	return `${trimQuotesAndBackslashes(JSON.stringify(oldValue))}->${trimQuotesAndBackslashes(JSON.stringify(newValue))} ${reasonStr}`;
}

/**
 * Legacy single-variable updater matching upstream `Mvu.setMvuVariable`.
 */
export async function updateVariable(
	statData: Record<string, unknown>,
	path: string,
	newValue: unknown,
	reason = '',
	isRecursive = false,
	emit?: MvuEmitFn
): Promise<boolean> {
	const internal = statData.$internal as
		{ display_data?: Record<string, unknown>; delta_data?: Record<string, unknown> } | undefined;
	const displayData = internal?.display_data;
	const deltaData = internal?.delta_data;
	if (!hasPath(statData, path)) return false;

	const currentValue = getPath(statData, path);
	const reasonStr = reason ? `(${reason})` : '';
	if (Array.isArray(currentValue) && currentValue.length === 2) {
		const oldValue = deepClone(currentValue[0]);
		currentValue[0] = newValue;
		setPath(statData, path, currentValue);
		const displayStr = formatDisplayString(oldValue, newValue, reasonStr);
		if (displayData) setPath(displayData, path, displayStr);
		if (deltaData) setPath(deltaData, path, displayStr);
		if (isRecursive && emit) {
			await emit(MVU_EVENTS.SINGLE_VARIABLE_UPDATED, statData, path, oldValue, newValue);
		}
		return true;
	}

	const oldValue = deepClone(currentValue);
	setPath(statData, path, newValue);
	const displayStr = formatDisplayString(oldValue, newValue, reasonStr);
	if (displayData) setPath(displayData, path, displayStr);
	if (deltaData) setPath(deltaData, path, displayStr);
	if (isRecursive && emit) {
		await emit(MVU_EVENTS.SINGLE_VARIABLE_UPDATED, statData, path, oldValue, newValue);
	}
	return true;
}

/**
 * Parses and applies all MVU update commands in `currentMessageContent` onto `variables`
 * in place, emitting lifecycle events in upstream order.
 */
export async function updateVariables(
	currentMessageContent: string,
	variables: MvuData,
	options: UpdateVariablesOptions = {}
): Promise<boolean> {
	const emit: MvuEmitFn = options.emit ?? (() => {});
	const errors = options.errors;

	const variablesBeforeUpdate: MvuData = deepClone(variables);
	const outStatus: MvuData = deepClone(variables);
	const deltaStatData: Record<string, unknown> = {};

	const processedContent = options.substituteMacros
		? options.substituteMacros(currentMessageContent)
		: currentMessageContent;

	const commands = extractCommands(processedContent);

	if (!outStatus.stat_data || typeof outStatus.stat_data !== 'object') {
		outStatus.stat_data = {};
	}
	if (!variables.stat_data || typeof variables.stat_data !== 'object') {
		variables.stat_data = {};
	}

	setPath(variables.stat_data, '$internal', {
		display_data: outStatus.stat_data,
		delta_data: deltaStatData
	});
	await emit(MVU_EVENTS.VARIABLE_UPDATE_STARTED, variables);

	let currentCommand: Command | undefined;
	const outError = (content: string) => {
		const command = currentCommand?.full_match ?? 'unknown command';
		const title = `[MVU] Variable update error: ${command}`;
		console.warn(`${title}\n${content}`);
		errors?.push(`${title}\n${content}`);
	};

	const schema = variables.schema;
	const strictTemplate = schema?.strictTemplate ?? false;
	const concatTemplateArray = schema?.concatTemplateArray ?? true;
	const strictSet = schema?.strictSet ?? false;

	for (const cmd of commands) {
		if (cmd.type === 'remove') cmd.type = 'delete';
		else if (cmd.type === 'assign') cmd.type = 'insert';
		else if (cmd.type === 'unset') cmd.type = 'delete';
	}

	await emit(MVU_EVENTS.COMMAND_PARSED, variables, commands, currentMessageContent);
	await emit(
		`${MVU_EVENTS.COMMAND_PARSED}_for_zod`,
		variables,
		commands,
		currentMessageContent,
		errors === undefined ? undefined : (err: string) => errors.push(err)
	);
	await emit(
		`${MVU_EVENTS.COMMAND_PARSED}_ended_for_zod`,
		variables,
		commands,
		currentMessageContent
	);

	pathFixPass(commands);

	for (const command of commands) {
		const path = command.args[0];
		const reasonStr = command.reason ? `(${command.reason})` : '';
		let displayStr = '';
		currentCommand = command;

		switch (command.type) {
			case 'set': {
				if (path !== '' && !hasPath(variables.stat_data, path)) {
					outError(`Path '${path}' does not exist in stat_data; set skipped. ${reasonStr}`);
					continue;
				}

				let oldValue =
					path === '' ? deepClone(variables.stat_data) : getPath(variables.stat_data, path);

				let newValue = parseCommandValue(command.args.at(-1)!);
				if (newValue instanceof Date) {
					newValue = newValue.toISOString();
				}

				let isPathVWD = false;
				if (
					!strictSet &&
					Array.isArray(oldValue) &&
					oldValue.length === 2 &&
					typeof oldValue[1] === 'string' &&
					!Array.isArray(oldValue[0])
				) {
					const oldValueCopy = deepClone(oldValue[0]);
					oldValue[0] =
						typeof oldValue[0] === 'number' && newValue !== null ? Number(newValue) : newValue;
					oldValue = oldValueCopy;
					isPathVWD = true;
				} else if (
					typeof oldValue === 'number' &&
					newValue !== null &&
					typeof newValue === 'string'
				) {
					setPath(variables.stat_data, path, Number(newValue));
				} else if (path) {
					setPath(variables.stat_data, path, newValue);
				} else {
					variables.stat_data = newValue as MvuData['stat_data'];
				}

				let finalNewValue = path === '' ? variables.stat_data : getPath(variables.stat_data, path);

				if (isPathVWD && Array.isArray(finalNewValue)) {
					finalNewValue = finalNewValue[0];
				}

				if (!strictSet && isValueWithDescription(oldValue) && Array.isArray(finalNewValue)) {
					displayStr = formatDisplayString(oldValue[0], finalNewValue[0], reasonStr);
				} else {
					displayStr = formatDisplayString(oldValue, finalNewValue, reasonStr);
				}

				await emit(
					MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
					variables.stat_data,
					path,
					oldValue,
					finalNewValue
				);
				break;
			}

			case 'insert':
			case 'assign': {
				const targetPath = path;
				const existingValue =
					targetPath === '' ? variables.stat_data : getPath(variables.stat_data, targetPath);
				const targetSchema = getSchemaForPath(schema, targetPath);

				if (
					existingValue !== undefined &&
					existingValue !== null &&
					!Array.isArray(existingValue) &&
					!isObjectLike(existingValue)
				) {
					outError(
						`Cannot assign into path '${targetPath}' because it holds a primitive (${typeof existingValue}). ${reasonStr}`
					);
					continue;
				}

				if (targetSchema) {
					if (targetSchema.type === 'object' && targetSchema.extensible === false) {
						if (command.args.length === 2) {
							outError(
								`SCHEMA VIOLATION: Cannot merge into non-extensible object '${targetPath}'. ${reasonStr}`
							);
							continue;
						}
						if (command.args.length >= 3) {
							const newKey = String(parseCommandValue(command.args[1]));
							if (!Object.prototype.hasOwnProperty.call(targetSchema.properties, newKey)) {
								outError(
									`SCHEMA VIOLATION: Cannot assign unknown key '${newKey}' into non-extensible object '${targetPath}'. ${reasonStr}`
								);
								continue;
							}
						}
					} else if (
						targetSchema.type === 'array' &&
						(targetSchema.extensible === false || targetSchema.extensible === undefined)
					) {
						outError(
							`SCHEMA VIOLATION: Cannot assign into non-extensible array '${targetPath}'. ${reasonStr}`
						);
						continue;
					}
				} else if (
					targetPath !== '' &&
					!getPath(variables.stat_data, pathSegmentsToLodashPath(toPath(targetPath).slice(0, -1)))
				) {
					outError(
						`Cannot assign into non-existent path '${targetPath}' without an extensible parent. ${reasonStr}`
					);
					continue;
				}

				const oldValue = deepClone(existingValue);
				let successful = false;

				if (command.args.length === 2) {
					let valueToAssign = parseCommandValue(command.args[1]);
					if (valueToAssign instanceof Date) {
						valueToAssign = valueToAssign.toISOString();
					} else if (Array.isArray(valueToAssign)) {
						valueToAssign = valueToAssign.map((item) =>
							item instanceof Date ? item.toISOString() : item
						);
					}

					let collection =
						targetPath === '' ? variables.stat_data : getPath(variables.stat_data, path);

					if (!Array.isArray(collection) && !isObjectLike(collection)) {
						collection = Array.isArray(valueToAssign) ? [] : {};
						setPath(variables.stat_data, path, collection);
					}

					if (Array.isArray(collection)) {
						const template =
							targetSchema && isArraySchema(targetSchema) ? targetSchema.template : undefined;
						valueToAssign = applyTemplate(
							valueToAssign,
							template,
							strictTemplate,
							concatTemplateArray
						);
						collection.push(valueToAssign);
						displayStr = `ASSIGNED ${JSON.stringify(valueToAssign)} into array '${path}' ${reasonStr}`;
						successful = true;
					} else if (isObjectLike(collection)) {
						if (isPlainObject(valueToAssign)) {
							mergeDeep(collection, valueToAssign);
							displayStr = `MERGED object ${JSON.stringify(valueToAssign)} into object '${path}' ${reasonStr}`;
							successful = true;
						} else {
							outError(
								Array.isArray(valueToAssign)
									? `Cannot merge array into object at '${path}'.`
									: `Cannot merge non-object into object at '${path}'.`
							);
							continue;
						}
					}
				} else if (command.args.length >= 3) {
					let valueToAssign = parseCommandValue(command.args[2]);
					const keyOrIndex = parseCommandValue(command.args[1]);

					if (valueToAssign instanceof Date) {
						valueToAssign = valueToAssign.toISOString();
					} else if (Array.isArray(valueToAssign)) {
						valueToAssign = valueToAssign.map((item) =>
							item instanceof Date ? item.toISOString() : item
						);
					}

					let collection =
						targetPath === '' ? variables.stat_data : getPath(variables.stat_data, path);

					const template =
						targetSchema && (isArraySchema(targetSchema) || isObjectSchema(targetSchema))
							? targetSchema.template
							: undefined;

					if (Array.isArray(collection) && (typeof keyOrIndex === 'number' || keyOrIndex === '-')) {
						const insertIndex = keyOrIndex === '-' ? collection.length : keyOrIndex;
						const positionLabel = keyOrIndex === '-' || keyOrIndex === -1 ? 'tail' : keyOrIndex;
						valueToAssign = applyTemplate(
							valueToAssign,
							template,
							strictTemplate,
							concatTemplateArray
						);
						collection.splice(insertIndex, 0, valueToAssign);
						displayStr = `ASSIGNED ${JSON.stringify(valueToAssign)} into '${path}' at index ${positionLabel} ${reasonStr}`;
						successful = true;
					} else if (isObjectLike(collection)) {
						valueToAssign = applyTemplate(
							valueToAssign,
							template,
							strictTemplate,
							concatTemplateArray
						);
						(collection as Record<string, unknown>)[String(keyOrIndex)] = valueToAssign;
						displayStr = `ASSIGNED key '${String(keyOrIndex)}' with value ${JSON.stringify(valueToAssign)} into object '${path}' ${reasonStr}`;
						successful = true;
					} else {
						const newObj: Record<string, unknown> = {};
						setPath(variables.stat_data, path, newObj);
						valueToAssign = applyTemplate(
							valueToAssign,
							template,
							strictTemplate,
							concatTemplateArray
						);
						newObj[String(keyOrIndex)] = valueToAssign;
						displayStr = `CREATED object at '${path}' and ASSIGNED key '${String(keyOrIndex)}' ${reasonStr}`;
						successful = true;
					}
				}

				if (successful) {
					const newValue = isNullOrWhiteSpace(path)
						? variables.stat_data
						: getPath(variables.stat_data, path);
					await emit(
						MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
						variables.stat_data,
						path,
						oldValue,
						newValue
					);
					if (targetSchema) {
						try {
							const currentDataClone = deepClone(newValue);
							const newSchema = generateSchema(currentDataClone, targetSchema);
							mergeDeep(targetSchema, newSchema);
							cleanUpMetadata(newValue);
						} catch (error) {
							outError(
								`Failed to resolve template metadata at '${path}': ${error instanceof Error ? error.message : String(error)}`
							);
						}
					}
				} else {
					outError(`Invalid arguments for _.assign at path '${path}'.`);
					continue;
				}
				break;
			}

			case 'unset':
			case 'delete':
			case 'remove': {
				const pathParts = toPath(path);
				const lastPart = pathParts[pathParts.length - 1] ?? '';
				const isArrayElementPath = /^\d+$/.test(lastPart);

				if (command.args.length === 1 && isArrayElementPath) {
					const containerPath = pathSegmentsToLodashPath(pathParts.slice(0, -1));
					const container = getPath(variables.stat_data, containerPath);
					const indexToRemove = parseInt(lastPart, 10);

					if (Array.isArray(container) && indexToRemove < container.length) {
						const originalArray = deepClone(container);
						container.splice(indexToRemove, 1);
						await emit(
							MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
							variables.stat_data,
							containerPath,
							originalArray,
							container
						);
						continue;
					}
				}

				if (!hasPath(variables.stat_data, path)) {
					outError(`Path '${path}' is undefined in remove command.`);
					continue;
				}

				let containerPath = path;
				let keyOrIndexToRemove: string | number | undefined;

				if (command.args.length > 1) {
					const parsed = parseCommandValue(command.args[1]);
					keyOrIndexToRemove =
						typeof parsed === 'string'
							? trimQuotesAndBackslashes(parsed)
							: typeof parsed === 'number'
								? parsed
								: undefined;
				} else {
					const parts = toPath(path);
					const last = parts.pop();
					if (last) {
						keyOrIndexToRemove = /^\d+$/.test(last) ? Number(last) : last;
						containerPath = pathSegmentsToLodashPath(parts);
					}
				}

				if (keyOrIndexToRemove === undefined) {
					outError(`Could not determine deletion target at path '${path}'. ${reasonStr}`);
					continue;
				}
				if (containerPath !== '' && !hasPath(variables.stat_data, containerPath)) {
					outError(`Cannot remove from non-existent path '${containerPath}'. ${reasonStr}`);
					continue;
				}

				const containerSchema = getSchemaForPath(schema, containerPath);
				if (containerSchema) {
					if (containerSchema.type === 'array') {
						if (containerSchema.extensible !== true) {
							outError(
								`SCHEMA VIOLATION: Cannot remove element from non-extensible array '${containerPath}'. ${reasonStr}`
							);
							continue;
						}
					} else if (containerSchema.type === 'object') {
						const keyString = String(keyOrIndexToRemove);
						if (
							Object.prototype.hasOwnProperty.call(containerSchema.properties, keyString) &&
							containerSchema.properties[keyString].required === true
						) {
							outError(
								`SCHEMA VIOLATION: Cannot remove required key '${keyString}' from '${containerPath}'. ${reasonStr}`
							);
							continue;
						}
					}
				}

				const targetToRemove =
					command.args.length > 1 ? parseCommandValue(command.args[1]) : undefined;
				let itemRemoved = false;

				if (targetToRemove === undefined) {
					const oldValue = getPath(variables.stat_data, path);
					unsetPath(variables.stat_data, path);
					displayStr = `REMOVED path '${path}' ${reasonStr}`;
					itemRemoved = true;
					await emit(
						MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
						variables.stat_data,
						path,
						oldValue,
						undefined
					);
				} else {
					const collection = getPath(variables.stat_data, path);
					if (!Array.isArray(collection) && !isObjectLike(collection)) {
						outError(`Cannot remove from non-collection path '${path}'. ${reasonStr}`);
						continue;
					}

					if (Array.isArray(collection)) {
						const originalArray = deepClone(collection);
						const indexToRemove =
							typeof targetToRemove === 'number'
								? targetToRemove
								: collection.findIndex((item) => isEqual(item, targetToRemove));

						if (indexToRemove >= 0 && indexToRemove < collection.length) {
							collection.splice(indexToRemove, 1);
							itemRemoved = true;
							displayStr = `REMOVED item from '${path}' ${reasonStr}`;
							await emit(
								MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
								variables.stat_data,
								path,
								originalArray,
								collection
							);
						}
					} else if (isObjectLike(collection)) {
						const rec = collection as Record<string, unknown>;
						if (typeof targetToRemove === 'number') {
							const keys = Object.keys(rec);
							if (targetToRemove >= 0 && targetToRemove < keys.length) {
								const keyToRemove = keys[targetToRemove];
								delete rec[keyToRemove];
								itemRemoved = true;
								displayStr = `REMOVED ${targetToRemove + 1}th entry ('${keyToRemove}') from object '${path}' ${reasonStr}`;
							}
						} else {
							const keyToRemove = String(targetToRemove);
							if (Object.prototype.hasOwnProperty.call(rec, keyToRemove)) {
								delete rec[keyToRemove];
								itemRemoved = true;
								displayStr = `REMOVED key '${keyToRemove}' from object '${path}' ${reasonStr}`;
							}
						}
					}
				}

				if (!itemRemoved) {
					outError(`Failed to execute remove at path '${path}'.`);
					continue;
				}
				break;
			}

			case 'add': {
				if (!hasPath(variables.stat_data, path)) {
					outError(`Path '${path}' does not exist in stat_data; add skipped. ${reasonStr}`);
					continue;
				}
				const initialValue = deepClone(getPath(variables.stat_data, path));
				const oldValue = getPath(variables.stat_data, path);
				let valueToAdd: unknown = oldValue;
				const isVWD = isValueWithDescription(oldValue) && typeof oldValue[0] !== 'object';

				if (isVWD && Array.isArray(oldValue)) {
					valueToAdd = oldValue[0];
				}

				let potentialDate: Date | null = null;
				if (valueToAdd instanceof Date) {
					potentialDate = valueToAdd;
				} else if (typeof valueToAdd === 'string') {
					const parsedDate = new Date(valueToAdd);
					if (!Number.isNaN(parsedDate.getTime()) && Number.isNaN(Number(valueToAdd))) {
						potentialDate = parsedDate;
					}
				}

				if (command.args.length === 2) {
					const delta = parseCommandValue(command.args[1]);

					if (potentialDate) {
						if (typeof delta !== 'number') {
							outError(`Date delta '${command.args[1]}' is not a number. ${reasonStr}`);
							continue;
						}
						const newDate = new Date(potentialDate.getTime() + delta);
						const finalValueToSet = newDate.toISOString();
						if (isVWD && Array.isArray(oldValue)) {
							oldValue[0] = finalValueToSet;
							setPath(variables.stat_data, path, oldValue);
						} else {
							setPath(variables.stat_data, path, finalValueToSet);
						}
						const finalNewValue = getPath(variables.stat_data, path);
						if (isVWD && Array.isArray(initialValue) && Array.isArray(finalNewValue)) {
							displayStr = `${JSON.stringify(initialValue[0])}->${JSON.stringify(finalNewValue[0])} ${reasonStr}`;
						} else {
							displayStr = `${JSON.stringify(initialValue)}->${JSON.stringify(finalNewValue)} ${reasonStr}`;
						}
						await emit(
							MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
							variables.stat_data,
							path,
							initialValue,
							finalNewValue
						);
					} else if (typeof valueToAdd === 'number') {
						if (typeof delta !== 'number') {
							outError(`Delta '${command.args[1]}' is not a number. ${reasonStr}`);
							continue;
						}
						let newValue = valueToAdd + delta;
						newValue = parseFloat(newValue.toPrecision(12));
						if (isVWD && Array.isArray(oldValue)) {
							oldValue[0] = newValue;
							setPath(variables.stat_data, path, oldValue);
						} else {
							setPath(variables.stat_data, path, newValue);
						}
						const finalNewValue = getPath(variables.stat_data, path);
						if (isVWD && Array.isArray(initialValue) && Array.isArray(finalNewValue)) {
							displayStr = `${JSON.stringify(initialValue[0])}->${JSON.stringify(finalNewValue[0])} ${reasonStr}`;
						} else {
							displayStr = `${JSON.stringify(initialValue)}->${JSON.stringify(finalNewValue)} ${reasonStr}`;
						}
						await emit(
							MVU_EVENTS.SINGLE_VARIABLE_UPDATED,
							variables.stat_data,
							path,
							initialValue,
							finalNewValue
						);
					} else {
						outError(`Value at '${path}' is not a date or number. ${reasonStr}`);
						continue;
					}
				} else {
					outError(`Invalid argument count for _.add at '${path}'. ${reasonStr}`);
					continue;
				}
				break;
			}
		}

		if (displayStr) {
			setPath(outStatus.stat_data, path, displayStr);
			setPath(deltaStatData, path, displayStr);
		}
	}

	variables.display_data = outStatus.stat_data;
	variables.delta_data = deltaStatData;
	await emit(MVU_EVENTS.VARIABLE_UPDATE_ENDED, variables, variablesBeforeUpdate);
	unsetPath(variables.stat_data, '$internal');

	const isModified = !isEqual(variables.stat_data, variablesBeforeUpdate.stat_data);
	if (isModified) {
		reconcileAndApplySchema(variables);
	}
	await emit(`${MVU_EVENTS.VARIABLE_UPDATE_ENDED}_for_zod`, variables, variablesBeforeUpdate);

	return isModified;
}
