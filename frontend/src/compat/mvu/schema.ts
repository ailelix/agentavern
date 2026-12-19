/**
 * Ported from MagicalAstrogy/MagVarUpdate (branch `beta`, commit d8c59bf).
 * Original source: src/function/schema.ts
 * License: MIT (Copyright (c) 2025 MagicalAstrogy & StageDog.)
 */

import {
	isArraySchema,
	isObjectSchema,
	type ArraySchemaNode,
	type MvuData,
	type ObjectSchemaNode,
	type RootAdditionalProps,
	type SchemaNode,
	type StatData,
	type TemplateType
} from './types.ts';
import { deepClone, hasPath, isDate, isObjectLike, toPath } from './utils.ts';

export const EXTENSIBLE_MARKER = '$__META_EXTENSIBLE__$';

/**
 * Recursively generates a schema node for a stat_data value,
 * optionally inheriting metadata from an existing schema node.
 */
export function generateSchema(
	data: unknown,
	oldSchemaNode?: SchemaNode,
	parentRecursiveExtensible = false
): SchemaNode {
	// Compatibility hack from upstream for mvu zod
	if ((oldSchemaNode as unknown) === '没有用别管这个') {
		return { type: 'any' };
	}

	if (Array.isArray(data)) {
		let isExtensible = false;
		let isRecursiveExtensible = parentRecursiveExtensible;
		let oldElementType: SchemaNode | undefined;
		let template: TemplateType | undefined;

		if (oldSchemaNode) {
			if (isArraySchema(oldSchemaNode)) {
				isExtensible = oldSchemaNode.extensible === true;
				isRecursiveExtensible =
					oldSchemaNode.recursiveExtensible === true || parentRecursiveExtensible;
				oldElementType = oldSchemaNode.elementType;
				template = oldSchemaNode.template;
			} else {
				console.error(`Type mismatch: expected array schema but got ${oldSchemaNode.type} at path`);
			}
		}

		const metaElementIndex = data.findIndex(
			(item) =>
				isObjectLike(item) &&
				!isDate(item) &&
				'$arrayMeta' in item &&
				'$meta' in item &&
				(item as Record<string, unknown>).$arrayMeta === true
		);

		if (metaElementIndex !== -1) {
			const metaElement = data[metaElementIndex] as {
				$meta?: { extensible?: boolean; template?: TemplateType };
			};
			if (metaElement.$meta?.extensible !== undefined) {
				isExtensible = metaElement.$meta.extensible;
			}
			if (metaElement.$meta?.template !== undefined) {
				template = metaElement.$meta.template;
			}
			data.splice(metaElementIndex, 1);
		}

		const markerIndex = data.indexOf(EXTENSIBLE_MARKER);
		if (markerIndex > -1) {
			isExtensible = true;
			data.splice(markerIndex, 1);
		}

		const schemaNode: ArraySchemaNode = {
			type: 'array',
			extensible: isExtensible || parentRecursiveExtensible,
			recursiveExtensible: isRecursiveExtensible,
			elementType:
				data.length > 0
					? generateSchema(data[0], oldElementType, isRecursiveExtensible)
					: { type: 'any' }
		};

		if (template !== undefined) {
			schemaNode.template = template;
		}

		return schemaNode;
	}

	if (isObjectLike(data) && !isDate(data)) {
		const typedData = data as StatData;

		let oldExtensible = false;
		let oldRecursiveExtensible = parentRecursiveExtensible;
		let oldProperties: ObjectSchemaNode['properties'] | undefined;

		if (oldSchemaNode) {
			if (isObjectSchema(oldSchemaNode)) {
				oldExtensible = oldSchemaNode.extensible === true;
				oldRecursiveExtensible =
					oldSchemaNode.recursiveExtensible === true || parentRecursiveExtensible;
				oldProperties = oldSchemaNode.properties;
			} else {
				console.error(
					`Type mismatch: expected object schema but got ${oldSchemaNode.type} at path`
				);
			}
		}

		const schemaNode: ObjectSchemaNode = {
			type: 'object',
			properties: {},
			extensible:
				oldExtensible ||
				typedData.$meta?.extensible === true ||
				typedData.$meta?.recursiveExtensible === true ||
				parentRecursiveExtensible,
			recursiveExtensible: oldRecursiveExtensible || typedData.$meta?.recursiveExtensible === true
		};

		if (typedData.$meta?.template !== undefined) {
			schemaNode.template = typedData.$meta.template;
		} else if (oldSchemaNode && isObjectSchema(oldSchemaNode) && oldSchemaNode.template) {
			schemaNode.template = oldSchemaNode.template;
		}

		const parentMeta = typedData.$meta;
		if (typedData.$meta) {
			delete typedData.$meta;
		}

		for (const key in typedData) {
			if (!Object.prototype.hasOwnProperty.call(typedData, key)) continue;
			const oldChildNode = oldProperties?.[key];
			const childRecursiveExtensible =
				schemaNode.extensible !== false && Boolean(schemaNode.recursiveExtensible);
			const childSchema = generateSchema(typedData[key], oldChildNode, childRecursiveExtensible);

			let isRequired = !schemaNode.extensible;
			if (Array.isArray(parentMeta?.required) && parentMeta.required.includes(key)) {
				isRequired = true;
			}
			if (oldChildNode?.required === false) {
				isRequired = false;
			} else if (oldChildNode?.required === true) {
				isRequired = true;
			}

			schemaNode.properties[key] = {
				...childSchema,
				required: isRequired
			};
		}
		return schemaNode;
	}

	const dataType = typeof data;
	if (dataType === 'string' || dataType === 'number' || dataType === 'boolean') {
		return { type: dataType };
	}
	return { type: 'any' };
}

/**
 * Resolves the schema node corresponding to a lodash-style data path.
 * Numeric segments traverse into `elementType` on array schemas.
 */
export function getSchemaForPath(
	schema: SchemaNode | null | undefined,
	path: string
): SchemaNode | null {
	if (!path || !schema) {
		return schema || null;
	}
	const pathSegments = toPath(path);
	let currentSchema: SchemaNode | null = schema;

	for (const segment of pathSegments) {
		if (!currentSchema) return null;

		if (/^\d+$/.test(segment)) {
			if (isArraySchema(currentSchema)) {
				currentSchema = currentSchema.elementType;
			} else {
				return null;
			}
		} else if (
			isObjectSchema(currentSchema) &&
			Object.prototype.hasOwnProperty.call(currentSchema.properties, segment)
		) {
			currentSchema = currentSchema.properties[segment] as SchemaNode;
		} else {
			return null;
		}
	}
	return currentSchema;
}

/**
 * Reconciles `variables.schema` with the current `variables.stat_data` while preserving
 * metadata and root-level flags from the previous schema and `$meta`.
 */
export function reconcileAndApplySchema(variables: MvuData): void {
	const currentDataClone = deepClone(variables.stat_data);
	const newSchema = generateSchema(currentDataClone, variables.schema);

	if (!isObjectSchema(newSchema)) {
		return;
	}

	const newSchemaWithProps = newSchema as ObjectSchemaNode & RootAdditionalProps;
	if (variables.schema?.strictTemplate !== undefined) {
		newSchemaWithProps.strictTemplate = variables.schema.strictTemplate;
	}
	if (variables.schema?.strictSet !== undefined) {
		newSchemaWithProps.strictSet = variables.schema.strictSet;
	}
	if (variables.schema?.concatTemplateArray !== undefined) {
		newSchemaWithProps.concatTemplateArray = variables.schema.concatTemplateArray;
	}
	if (hasPath(variables.stat_data, '$meta.strictTemplate')) {
		newSchemaWithProps.strictTemplate = variables.stat_data.$meta?.strictTemplate as boolean;
	}
	if (hasPath(variables.stat_data, '$meta.strictSet')) {
		newSchemaWithProps.strictSet = variables.stat_data.$meta?.strictSet as boolean;
	}
	if (hasPath(variables.stat_data, '$meta.concatTemplateArray')) {
		newSchemaWithProps.concatTemplateArray = variables.stat_data.$meta
			?.concatTemplateArray as boolean;
	}

	variables.schema = newSchemaWithProps;
}

function isMetaCarrier(value: unknown): value is Record<string, unknown> & { $meta?: unknown } {
	return isObjectLike(value) && !isDate(value);
}

/**
 * Recursively strips `$meta`, `$arrayMeta` entries, and `EXTENSIBLE_MARKER` from data.
 */
export function cleanUpMetadata(data: unknown): void {
	if (Array.isArray(data)) {
		let i = data.length;
		while (i--) {
			const item = data[i];
			if (item === EXTENSIBLE_MARKER) {
				data.splice(i, 1);
			} else if (
				isObjectLike(item) &&
				!isDate(item) &&
				'$arrayMeta' in item &&
				'$meta' in item &&
				(item as Record<string, unknown>).$arrayMeta === true
			) {
				data.splice(i, 1);
			} else {
				cleanUpMetadata(item);
			}
		}
	} else if (isMetaCarrier(data)) {
		delete data.$meta;
		for (const key in data) {
			if (Object.prototype.hasOwnProperty.call(data, key)) {
				cleanUpMetadata(data[key]);
			}
		}
	}
}
