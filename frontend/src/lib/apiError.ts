export class ApiError extends Error {
	status: number;
	code: string;
	variableRevision?: number;

	constructor(status: number, code: string, message: string, variableRevision?: number) {
		super(message);
		this.status = status;
		this.code = code;
		this.variableRevision = variableRevision;
	}
}
