// Errors the service raises itself; only these reach the host with their status (a script's own error never does).
export class HTTPError extends Error {
    constructor(status, message, code = "") {
        super(message);
        this.status = status;
        this.code = code;
    }
}

export function httpErr(status, message, code = "") {
    return new HTTPError(status, message, code);
}
