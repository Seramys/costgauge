export namespace analytics {
	
	export class Summary {
	    costUsd: number;
	    inputTokens: number;
	    outputTokens: number;
	    cacheReadTokens: number;
	    calls: number;
	    sessions: number;
	    days: number;
	    avgPerDay: number;
	    cacheHit: number;
	    priced: number;
	    unpriced: number;
	
	    static createFrom(source: any = {}) {
	        return new Summary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.costUsd = source["costUsd"];
	        this.inputTokens = source["inputTokens"];
	        this.outputTokens = source["outputTokens"];
	        this.cacheReadTokens = source["cacheReadTokens"];
	        this.calls = source["calls"];
	        this.sessions = source["sessions"];
	        this.days = source["days"];
	        this.avgPerDay = source["avgPerDay"];
	        this.cacheHit = source["cacheHit"];
	        this.priced = source["priced"];
	        this.unpriced = source["unpriced"];
	    }
	}

}

export namespace config {
	
	export class Budget {
	    name: string;
	    scope: string;
	    target: string;
	    period: string;
	    limit: number;
	    warn: number;
	    block: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Budget(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.scope = source["scope"];
	        this.target = source["target"];
	        this.period = source["period"];
	        this.limit = source["limit"];
	        this.warn = source["warn"];
	        this.block = source["block"];
	    }
	}
	export class Config {
	    version: number;
	    deviceId: string;
	    deviceName: string;
	    serverUrl?: string;
	    token?: string;
	    team?: string;
	    user?: string;
	    email?: string;
	    currency: string;
	    retentionDays: number;
	    guardWarnUsd: number;
	    guardStopUsd: number;
	    syncIntervalMinutes: number;
	    // Go type: time
	    lastSync?: any;
	    enabledTools: string[];
	    budgets?: Budget[];
	    projectMap?: Record<string, string>;
	    copilotOrg?: string;
	    policyEnforce: boolean;
	    aliases?: Record<string, string>;
	    discounts?: Record<string, number>;
	    telemetry: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Config(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.deviceId = source["deviceId"];
	        this.deviceName = source["deviceName"];
	        this.serverUrl = source["serverUrl"];
	        this.token = source["token"];
	        this.team = source["team"];
	        this.user = source["user"];
	        this.email = source["email"];
	        this.currency = source["currency"];
	        this.retentionDays = source["retentionDays"];
	        this.guardWarnUsd = source["guardWarnUsd"];
	        this.guardStopUsd = source["guardStopUsd"];
	        this.syncIntervalMinutes = source["syncIntervalMinutes"];
	        this.lastSync = this.convertValues(source["lastSync"], null);
	        this.enabledTools = source["enabledTools"];
	        this.budgets = this.convertValues(source["budgets"], Budget);
	        this.projectMap = source["projectMap"];
	        this.copilotOrg = source["copilotOrg"];
	        this.policyEnforce = source["policyEnforce"];
	        this.aliases = source["aliases"];
	        this.discounts = source["discounts"];
	        this.telemetry = source["telemetry"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace main {
	
	export class BudgetRow {
	    name: string;
	    scope: string;
	    target: string;
	    period: string;
	    limit: number;
	    spent: number;
	    percent: number;
	    warn: boolean;
	    over: boolean;
	
	    static createFrom(source: any = {}) {
	        return new BudgetRow(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.scope = source["scope"];
	        this.target = source["target"];
	        this.period = source["period"];
	        this.limit = source["limit"];
	        this.spent = source["spent"];
	        this.percent = source["percent"];
	        this.warn = source["warn"];
	        this.over = source["over"];
	    }
	}
	export class DayPoint {
	    date: string;
	    cost: number;
	    calls: number;
	
	    static createFrom(source: any = {}) {
	        return new DayPoint(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.date = source["date"];
	        this.cost = source["cost"];
	        this.calls = source["calls"];
	    }
	}
	export class FindingRow {
	    id: string;
	    level: string;
	    title: string;
	    desc: string;
	    saveUsd: number;
	    command: string;
	
	    static createFrom(source: any = {}) {
	        return new FindingRow(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.level = source["level"];
	        this.title = source["title"];
	        this.desc = source["desc"];
	        this.saveUsd = source["saveUsd"];
	        this.command = source["command"];
	    }
	}
	export class GroupRow {
	    name: string;
	    cost: number;
	    calls: number;
	    sessions: number;
	    inputTokens: number;
	    outputTokens: number;
	    cacheReadTokens: number;
	    share: number;
	    oneShot: number;
	    inputPrice: number;
	    outputPrice: number;
	
	    static createFrom(source: any = {}) {
	        return new GroupRow(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.cost = source["cost"];
	        this.calls = source["calls"];
	        this.sessions = source["sessions"];
	        this.inputTokens = source["inputTokens"];
	        this.outputTokens = source["outputTokens"];
	        this.cacheReadTokens = source["cacheReadTokens"];
	        this.share = source["share"];
	        this.oneShot = source["oneShot"];
	        this.inputPrice = source["inputPrice"];
	        this.outputPrice = source["outputPrice"];
	    }
	}
	export class ProviderInfo {
	    id: string;
	    name: string;
	
	    static createFrom(source: any = {}) {
	        return new ProviderInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	    }
	}
	export class RangeInfo {
	    label: string;
	    from: string;
	    to: string;
	    budget: number;
	    calls: number;
	    sessions: number;
	    cache: number;
	    avg: number;
	
	    static createFrom(source: any = {}) {
	        return new RangeInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.label = source["label"];
	        this.from = source["from"];
	        this.to = source["to"];
	        this.budget = source["budget"];
	        this.calls = source["calls"];
	        this.sessions = source["sessions"];
	        this.cache = source["cache"];
	        this.avg = source["avg"];
	    }
	}
	export class ToolScan {
	    id: string;
	    name: string;
	    events: number;
	    notes: string[];
	
	    static createFrom(source: any = {}) {
	        return new ToolScan(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.events = source["events"];
	        this.notes = source["notes"];
	    }
	}
	export class ScanResult {
	    added: number;
	    tools: ToolScan[];
	
	    static createFrom(source: any = {}) {
	        return new ScanResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.added = source["added"];
	        this.tools = this.convertValues(source["tools"], ToolScan);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Snapshot {
	    period: string;
	    label: string;
	    summary: analytics.Summary;
	    previous: analytics.Summary;
	    days: DayPoint[];
	    forecast: number;
	    sessions: model.Session[];
	    models: GroupRow[];
	    projects: GroupRow[];
	    tools: GroupRow[];
	    categories: GroupRow[];
	    findings: FindingRow[];
	    budgets: BudgetRow[];
	    oneShot: number;
	    range: RangeInfo;
	    config: config.Config;
	    events: number;
	    // Go type: time
	    generatedAt: any;
	
	    static createFrom(source: any = {}) {
	        return new Snapshot(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.period = source["period"];
	        this.label = source["label"];
	        this.summary = this.convertValues(source["summary"], analytics.Summary);
	        this.previous = this.convertValues(source["previous"], analytics.Summary);
	        this.days = this.convertValues(source["days"], DayPoint);
	        this.forecast = source["forecast"];
	        this.sessions = this.convertValues(source["sessions"], model.Session);
	        this.models = this.convertValues(source["models"], GroupRow);
	        this.projects = this.convertValues(source["projects"], GroupRow);
	        this.tools = this.convertValues(source["tools"], GroupRow);
	        this.categories = this.convertValues(source["categories"], GroupRow);
	        this.findings = this.convertValues(source["findings"], FindingRow);
	        this.budgets = this.convertValues(source["budgets"], BudgetRow);
	        this.oneShot = source["oneShot"];
	        this.range = this.convertValues(source["range"], RangeInfo);
	        this.config = this.convertValues(source["config"], config.Config);
	        this.events = source["events"];
	        this.generatedAt = this.convertValues(source["generatedAt"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace model {
	
	export class Session {
	    id: string;
	    tool: string;
	    project: string;
	    models: string[];
	    // Go type: time
	    start: any;
	    // Go type: time
	    end: any;
	    events: number;
	    calls: number;
	    inputTokens: number;
	    outputTokens: number;
	    cacheReadTokens: number;
	    costUsd: number;
	    category: string;
	
	    static createFrom(source: any = {}) {
	        return new Session(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.tool = source["tool"];
	        this.project = source["project"];
	        this.models = source["models"];
	        this.start = this.convertValues(source["start"], null);
	        this.end = this.convertValues(source["end"], null);
	        this.events = source["events"];
	        this.calls = source["calls"];
	        this.inputTokens = source["inputTokens"];
	        this.outputTokens = source["outputTokens"];
	        this.cacheReadTokens = source["cacheReadTokens"];
	        this.costUsd = source["costUsd"];
	        this.category = source["category"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

