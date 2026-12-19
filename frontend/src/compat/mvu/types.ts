/**
 * Ported from MagicalAstrogy/MagVarUpdate (branch `beta`, commit d8c59bf).
 * Original source: src/variable_def.ts
 * License: MIT (Copyright (c) 2025 MagicalAstrogy & StageDog.)
 */

export type TemplateType = StatData | StatData[] | unknown[];

export type StatDataMeta = {
	extensible?: boolean;
	recursiveExtensible?: boolean;
	required?: string[];
	template?: TemplateType;
	[key: string]: unknown;
};

export type JSONPrimitive = string | number | boolean | null;

export type StatData = {
	[key: string]: unknown;
} & {
	$meta?: StatDataMeta;
	$arrayMeta?: boolean;
};

export type SchemaNode = ObjectSchemaNode | ArraySchemaNode | PrimitiveSchemaNode;

export type ObjectSchemaNode = {
	type: 'object';
	properties: {
		[key: string]: SchemaNode & { required?: boolean };
	};
	extensible?: boolean;
	template?: TemplateType;
	recursiveExtensible?: boolean;
};

export type ArraySchemaNode = {
	type: 'array';
	elementType: SchemaNode;
	extensible?: boolean;
	template?: TemplateType;
	recursiveExtensible?: boolean;
};

export type PrimitiveSchemaNode = {
	type: 'string' | 'number' | 'boolean' | 'any';
};

export type ValueWithDescription<T> = [T, string];

export function isValueWithDescription(value: unknown): value is ValueWithDescription<unknown> {
	return Array.isArray(value) && value.length === 2 && typeof value[1] === 'string';
}

export function isArraySchema(value: SchemaNode): value is ArraySchemaNode {
	return value.type === 'array';
}

export function isObjectSchema(value: SchemaNode): value is ObjectSchemaNode {
	return value.type === 'object';
}

export function isPrimitiveSchema(value: SchemaNode): value is PrimitiveSchemaNode {
	return (
		value.type === 'string' ||
		value.type === 'number' ||
		value.type === 'boolean' ||
		value.type === 'any'
	);
}

export type RootAdditionalProps = {
	strictTemplate?: boolean;
	concatTemplateArray?: boolean;
	strictSet?: boolean;
};

export type RootAdditionalMetaProps = {
	$meta?: StatDataMeta & RootAdditionalProps;
};

export type InternalData = {
	display_data: Record<string, unknown>;
	delta_data: Record<string, unknown>;
};

export const MVU_EXPORTED_EVENTS = {
	INVOKE_MVU_PROCESS: 'mag_invoke_mvu',
	UPDATE_VARIABLE: 'mag_update_variable'
} as const;

export const MVU_EVENTS = {
	VARIABLE_INITIALIZED: 'mag_variable_initialized',
	VARIABLE_UPDATE_STARTED: 'mag_variable_update_started',
	COMMAND_PARSED: 'mag_command_parsed',
	VARIABLE_UPDATE_ENDED: 'mag_variable_update_ended',
	BEFORE_MESSAGE_UPDATE: 'mag_before_message_update',
	/** @deprecated */
	SINGLE_VARIABLE_UPDATED: 'mag_variable_updated'
} as const;

export type MvuData = {
	initialized_lorebooks: Record<string, unknown[]>;
	stat_data: StatData & RootAdditionalMetaProps & { $internal?: InternalData };
	schema?: ObjectSchemaNode & Partial<RootAdditionalProps>;
	display_data?: Record<string, unknown>;
	delta_data?: Record<string, unknown>;
	[key: string]: unknown;
};

export function createEmptyMvuData(): MvuData {
	return {
		display_data: {},
		initialized_lorebooks: {},
		stat_data: {},
		delta_data: {},
		schema: {
			type: 'object',
			properties: {}
		}
	};
}

export function isMvuData(variables: unknown): variables is MvuData {
	if (!variables || typeof variables !== 'object') return false;
	const rec = variables as Record<string, unknown>;
	return rec.stat_data !== undefined && rec.schema !== undefined;
}

export type UpdateContext = {
	variables: MvuData;
	message_id: number;
	swipe_id: number;
	message_content: string;
};

export type CommandNames =
	'set' | 'insert' | 'assign' | 'remove' | 'unset' | 'delete' | 'add' | 'move';

export interface Command {
	type: CommandNames;
	full_match: string;
	args: string[];
	reason: string;
}

export type CommandInfo =
	SetCommandInfo | InsertCommandInfo | DeleteCommandInfo | AddCommandInfo | MoveCommandInfo;

type SetCommandInfo = {
	type: 'set';
	full_match: string;
	args:
		| [path: string, new_value_literal: string]
		| [path: string, expected_old_value_literal: string, new_value_literal: string];
	reason: string;
};

type InsertCommandInfo = {
	type: 'insert';
	full_match: string;
	args:
		| [path: string, value_literal: string]
		| [path: string, index_or_key_literal: string, value_literal: string];
	reason: string;
};

type DeleteCommandInfo = {
	type: 'delete';
	full_match: string;
	args: [path: string] | [path: string, index_or_key_or_value_literal: string];
	reason: string;
};

type AddCommandInfo = {
	type: 'add';
	full_match: string;
	args: [path: string, delta_or_toggle_literal: string];
	reason: string;
};

type MoveCommandInfo = {
	type: 'move';
	full_match: string;
	args: [from: string, to: string];
	reason: string;
};

export type MvuEmitFn = (event: string, ...args: unknown[]) => Promise<void> | void;
