/**
 * 代码块的语言: 写了具体语言照写的用; 没写或写成纯文本 (text 等) 时按内容认 JSON, HTTP 报文, shell, SQL, Python 与 XML/HTML,
 * 认不出的保持原样 (纯文本). 只看开头几行的形状, 不猜输出与日志.
 */

/** 等同于没写语言的标注. */
const PLAIN = new Set(["text", "txt", "plain", "plaintext", "console", "output"]);

/** 超长内容不猜 (与宿主高亮的上限同量级). */
const MAX_DETECT_CHARS = 128 * 1024;

const HTTP_REQUEST = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|TRACE|CONNECT) \S+( HTTP\/\d(\.\d)?)?$/;
const HTTP_RESPONSE = /^HTTP\/\d(\.\d)? \d{3}\b/;
const MARKUP = /^(<\?xml\b|<!doctype\b|<html\b|<svg\b)/i;
const SHELL_PROMPT = /^(\$|[\w.-]+@[\w.-]+:\S*[$#]) /;
const SHELL_COMMAND = new RegExp(
    `^(sudo |[A-Z_][A-Z0-9_]*=\\S* )*(${[
        "curl",
        "wget",
        "http",
        "https",
        "python3?",
        "php",
        "perl",
        "ruby",
        "node",
        "java",
        "mysql",
        "mysqldump",
        "psql",
        "redis-cli",
        "mongo",
        "mongosh",
        "sqlcmd",
        "sqlplus",
        "ssh",
        "sshpass",
        "scp",
        "nc",
        "ncat",
        "nmap",
        "masscan",
        "dig",
        "nslookup",
        "whois",
        "openssl",
        "git",
        "docker",
        "kubectl",
        "helm",
        "aws",
        "aliyun",
        "az",
        "gcloud",
        "tccli",
        "ossutil",
        "export",
        "echo",
        "printf",
        "cat",
        "ls",
        "cd",
        "grep",
        "awk",
        "sed",
        "head",
        "tail",
        "find",
        "id",
        "whoami",
        "uname",
        "hostname",
        "chmod",
        "base64",
        "xxd",
        "jq",
        "ffuf",
        "gobuster",
        "dirsearch",
        "sqlmap",
        "hydra",
        "nuclei",
        "httpx",
        "unzip",
        "tar",
        "ps",
        "netstat",
        "ss",
        "ip",
        "ifconfig",
        "ping",
        "telnet",
        "smbclient",
        "rpcclient",
        "for \\w+ in",
        "while",
        "if \\[",
    ].join("|")})( (?![\u3400-\u9fff])|$)`,
);
const SQL =
    /^((SELECT|SHOW|INSERT INTO|UPDATE|DELETE FROM|CREATE|ALTER|DROP|GRANT|REVOKE|DESC|DESCRIBE|USE|EXPLAIN|COPY)\b|select\b.*\bfrom\b)/;
const PYTHON = /^(import [\w.]+|from [\w.]+ import |def \w+\s*\(|class \w+\s*[:(]|print\(|if __name__\b)/;

export function detectCodeLanguage(code: string): string | undefined {
    if (code.length > MAX_DETECT_CHARS) return undefined;
    const body = code.trim();
    if (body.startsWith("{") || body.startsWith("[")) {
        try {
            JSON.parse(body);
            return "json";
        } catch {
            // 不是完整 JSON (半截, 多段或日志), 接着按行认.
        }
    }
    const lines = body
        .split("\n")
        .map((line) => line.trim())
        .filter(Boolean);
    const first = lines[0];
    if (!first) return undefined;
    if (HTTP_REQUEST.test(first) || HTTP_RESPONSE.test(first)) return "http";
    if (MARKUP.test(first)) return /^<\?xml\b/i.test(first) ? "xml" : "html";
    if (first.startsWith("#!/")) return "bash";
    // 开头的注释行不算: shell 的 #, SQL 的 --, 其余的 //.
    const lead = lines.find((line) => !/^(#|--|\/\/)/.test(line));
    if (!lead) return undefined;
    if (SHELL_PROMPT.test(lead) || SHELL_COMMAND.test(lead)) return "bash";
    if (SQL.test(lead)) return "sql";
    if (PYTHON.test(lead)) return "python";
    return undefined;
}

/** 代码块实际按什么语言显示与高亮: 具体语言原样返回, 纯文本类标注先按内容认, 认不出时返回原标注. */
export function codeLanguage(lang: string | undefined, code: string): string | undefined {
    if (lang && !PLAIN.has(lang.toLowerCase())) return lang;
    return detectCodeLanguage(code) ?? lang;
}
