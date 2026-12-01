export namespace main {
	
	export class KeyProbeResult {
	    status: string;
	
	    static createFrom(source: any = {}) {
	        return new KeyProbeResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status = source["status"];
	    }
	}
	export class KeyRecord {
	    id: string;
	    provider: string;
	    name: string;
	    maskedValue: string;
	    createdAt: string;
	    updatedAt: string;
	
	    static createFrom(source: any = {}) {
	        return new KeyRecord(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.provider = source["provider"];
	        this.name = source["name"];
	        this.maskedValue = source["maskedValue"];
	        this.createdAt = source["createdAt"];
	        this.updatedAt = source["updatedAt"];
	    }
	}
	export class VaultStatus {
	    state: string;
	    filePath: string;
	    reason?: string;
	
	    static createFrom(source: any = {}) {
	        return new VaultStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.filePath = source["filePath"];
	        this.reason = source["reason"];
	    }
	}

}

