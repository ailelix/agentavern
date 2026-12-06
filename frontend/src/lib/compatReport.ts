export interface UnimplementedCall {
	card: string;
	api: string;
	count: number;
}

export interface CompatErrorRecord {
	time: string;
	source: string;
	floor?: number;
	message: string;
	stack?: string;
}

export interface WriteFailureRecord {
	time: string;
	op: string;
	message: string;
}

export interface CompatReportSnapshot {
	unimplemented: UnimplementedCall[];
	errors: CompatErrorRecord[];
	writeFailures: WriteFailureRecord[];
}

class CompatReportStore {
	private unimplementedMap = new Map<string, UnimplementedCall>();
	private errorList: CompatErrorRecord[] = [];
	private writeFailureList: WriteFailureRecord[] = [];
	private listeners = new Set<(snap: CompatReportSnapshot) => void>();

	snapshot(): CompatReportSnapshot {
		return {
			unimplemented: Array.from(this.unimplementedMap.values()),
			errors: [...this.errorList],
			writeFailures: [...this.writeFailureList]
		};
	}

	subscribe(fn: (snap: CompatReportSnapshot) => void): () => void {
		this.listeners.add(fn);
		fn(this.snapshot());
		return () => {
			this.listeners.delete(fn);
		};
	}

	private notify() {
		const snap = this.snapshot();
		for (const fn of this.listeners) {
			fn(snap);
		}
	}

	recordUnimplemented(card: string, api: string) {
		const key = `${card}::${api}`;
		const existing = this.unimplementedMap.get(key);
		if (existing) {
			existing.count += 1;
		} else {
			this.unimplementedMap.set(key, { card, api, count: 1 });
		}
		this.notify();
	}

	recordError(rec: Omit<CompatErrorRecord, 'time'>) {
		this.errorList.push({
			time: new Date().toLocaleTimeString(),
			...rec
		});
		if (this.errorList.length > 100) {
			this.errorList.shift();
		}
		this.notify();
	}

	recordWriteFailure(op: string, message: string) {
		this.writeFailureList.push({
			time: new Date().toLocaleTimeString(),
			op,
			message
		});
		if (this.writeFailureList.length > 100) {
			this.writeFailureList.shift();
		}
		this.notify();
	}

	reset() {
		this.unimplementedMap.clear();
		this.errorList = [];
		this.writeFailureList = [];
		this.notify();
	}

	formatAsText(): string {
		const snap = this.snapshot();
		const lines: string[] = [];
		lines.push('=== 未实现的 API 调用 ===');
		if (snap.unimplemented.length === 0) {
			lines.push('（无）');
		} else {
			for (const u of snap.unimplemented) {
				lines.push(`- [${u.card}] ${u.api} (${u.count} 次)`);
			}
		}
		lines.push('');
		lines.push('=== iframe / 脚本错误 ===');
		if (snap.errors.length === 0) {
			lines.push('（无）');
		} else {
			for (const e of snap.errors) {
				const loc = e.floor !== undefined ? `楼层#${e.floor} ` : '';
				lines.push(`- [${e.time}] ${loc}${e.source}: ${e.message}`);
			}
		}
		lines.push('');
		lines.push('=== 写入失败记录 ===');
		if (snap.writeFailures.length === 0) {
			lines.push('（无）');
		} else {
			for (const w of snap.writeFailures) {
				lines.push(`- [${w.time}] ${w.op}: ${w.message}`);
			}
		}
		return lines.join('\n');
	}
}

export const compatReport = new CompatReportStore();
