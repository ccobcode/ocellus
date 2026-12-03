import {
    Button,
    cn,
    Field,
    Input,
    InputGroup,
    InputGroupAddon,
    InputGroupButton,
    InputGroupInput,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from "@ocellus/design";
import { OctagonAlert, RotateCw } from "lucide-react";
import * as React from "react";
import { errText } from "@/lib/use-fetch";
import { type LocalePref, setLocalePref, useLocalePref, useT } from "@/i18n";
import { type AuthUser, type CaptchaData, fetchAuthCaptcha, signIn } from "@/ocellus/lib/client";
import "./login-page.css";

export function LoginPage({ onSuccess }: { onSuccess: (user: AuthUser) => void }) {
    const localePref = useLocalePref();
    const t = useT();
    const [username, setUsername] = React.useState("");
    const [password, setPassword] = React.useState("");
    const [showPassword, setShowPassword] = React.useState(false);
    const [captcha, setCaptcha] = React.useState("");
    const [challenge, setChallenge] = React.useState<CaptchaData | null>(null);
    const [loadingCaptcha, setLoadingCaptcha] = React.useState(true);
    const [busy, setBusy] = React.useState(false);
    const [error, setError] = React.useState("");
    const [errorSeq, setErrorSeq] = React.useState(0);

    const usernameInputRef = React.useRef<HTMLInputElement>(null);
    const captchaInputRef = React.useRef<HTMLInputElement>(null);
    const userId = React.useId();
    const passId = React.useId();
    const capId = React.useId();

    React.useEffect(() => {
        usernameInputRef.current?.focus();
    }, []);

    const fail = React.useCallback((msg: string) => {
        setError(msg);
        setErrorSeq((n) => n + 1);
    }, []);

    const refreshCaptcha = React.useCallback(async () => {
        setCaptcha("");
        setLoadingCaptcha(true);
        try {
            setChallenge(await fetchAuthCaptcha());
        } catch (err) {
            fail(t("login.unreachable") + errText(err));
        } finally {
            setLoadingCaptcha(false);
        }
    }, [fail, t]);

    React.useEffect(() => {
        void refreshCaptcha();
    }, [refreshCaptcha]);

    const submitDisabled = busy || !username || !password || !captcha || !challenge;

    const handleSubmit = async (ev: React.FormEvent) => {
        ev.preventDefault();
        if (submitDisabled || !challenge) return;
        setBusy(true);
        setError("");
        const res = await signIn({ username, password, captcha_id: challenge.id, captcha });
        if (res.ok && res.data) {
            onSuccess(res.data.user);
            return;
        }
        if (!res.ok) fail(res.message);
        setBusy(false);
        void refreshCaptcha();
        captchaInputRef.current?.focus();
    };

    return (
        <div
            data-theme="ink"
            data-theme-kind="dark"
            className="ocellus-login app-bg min-h-dvh w-full font-sans text-sm text-foreground"
        >
            <div className="flex min-h-dvh flex-col gap-3 p-3 md:flex-row">
                <aside className="relative isolate flex h-[clamp(200px,32dvh,280px)] flex-none flex-col overflow-hidden rounded-lg bg-(--app-bg) p-5 shadow-[inset_0_0_0_1px_var(--border)] md:sticky md:top-3 md:h-[calc(100dvh-24px)] md:flex-[1.15_1_0] md:rounded-xl md:px-9 md:py-8">
                    <div className="flex items-center gap-2.5 text-[14px] font-medium tracking-[-0.01em] text-foreground">
                        <img src="/brand/ocellus-icon-light.svg" alt="" aria-hidden="true" className="size-7" />
                        <span>{t("app.brand")}</span>
                    </div>
                    <div className="absolute inset-0 -z-10 flex min-h-0 flex-1 items-center justify-center md:static md:z-auto">
                        <img
                            src="/brand/ocellus-art.svg"
                            alt=""
                            aria-hidden="true"
                            className="h-full w-full object-cover md:h-auto md:max-h-full md:max-w-[660px] md:object-contain"
                        />
                    </div>
                </aside>

                <main className="flex flex-1 flex-col items-start px-3 pt-7 pb-10 md:items-center md:px-5 md:py-10 lg:px-8 lg:pt-8 lg:pb-[30px]">
                    <div className="flex w-full justify-end">
                        <Select value={localePref} onValueChange={(v) => setLocalePref(v as LocalePref)}>
                            <SelectTrigger aria-label={t("lang.label")} className="w-40">
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent align="end">
                                <SelectItem value="system">{t("lang.system")}</SelectItem>
                                <SelectItem value="en">{t("lang.en")}</SelectItem>
                                <SelectItem value="zh-CN">{t("lang.zh")}</SelectItem>
                            </SelectContent>
                        </Select>
                    </div>

                    <div className="flex w-full flex-1 items-center justify-center py-6">
                        <form
                            className="ocellus-login-form flex w-full max-w-[360px] flex-col gap-5 min-[1600px]:max-w-[400px]"
                            onSubmit={handleSubmit}
                            noValidate
                        >
                            <div className="mb-1.5 flex flex-col">
                                <h1 className="text-[20px] leading-[25px] font-medium tracking-[-0.02em] text-foreground">
                                    {t("login.title")}
                                </h1>
                                <p className="mt-1 text-muted-foreground">{t("login.desc")}</p>
                            </div>

                            <Field label={t("login.username")} htmlFor={userId}>
                                <Input
                                    ref={usernameInputRef}
                                    id={userId}
                                    autoComplete="username"
                                    required
                                    value={username}
                                    onChange={(e) => setUsername(e.target.value)}
                                />
                            </Field>

                            <Field label={t("login.password")} htmlFor={passId}>
                                <InputGroup>
                                    <InputGroupInput
                                        id={passId}
                                        type={showPassword ? "text" : "password"}
                                        autoComplete="current-password"
                                        required
                                        value={password}
                                        onChange={(e) => setPassword(e.target.value)}
                                    />
                                    <InputGroupAddon>
                                        <InputGroupButton
                                            className="ocellus-login-eye-btn"
                                            aria-label={t("login.showPassword")}
                                            aria-pressed={showPassword}
                                            title={t("login.showPassword")}
                                            onClick={() => setShowPassword((prev) => !prev)}
                                        >
                                            <svg
                                                viewBox="0 0 24 24"
                                                fill="none"
                                                stroke="currentColor"
                                                strokeWidth="2"
                                                strokeLinecap="round"
                                                strokeLinejoin="round"
                                                className="ocellus-login-eye size-3.5"
                                                aria-hidden="true"
                                            >
                                                <path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0" />
                                                <circle className="pupil" cx="12" cy="12" r="3" />
                                                <path className="cut" d="m3 3 18 18" />
                                                <path className="slash" d="m3 3 18 18" />
                                            </svg>
                                        </InputGroupButton>
                                    </InputGroupAddon>
                                </InputGroup>
                            </Field>

                            <Field label={t("login.captcha")} htmlFor={capId}>
                                <InputGroup>
                                    <InputGroupInput
                                        ref={captchaInputRef}
                                        id={capId}
                                        autoComplete="off"
                                        autoCapitalize="characters"
                                        spellCheck={false}
                                        maxLength={4}
                                        placeholder={t("login.captchaPlaceholder")}
                                        required
                                        value={captcha}
                                        onChange={(e) => setCaptcha(e.target.value)}
                                        className="font-mono tracking-[0.3em] uppercase placeholder:font-sans placeholder:tracking-normal placeholder:normal-case"
                                    />
                                    <button
                                        type="button"
                                        className={cn(
                                            "ocellus-login-captcha focus-ring relative grid w-[90px] shrink-0 self-stretch border-l border-border bg-background text-foreground",
                                            loadingCaptcha && "loading",
                                        )}
                                        aria-label={t("login.captchaRefresh")}
                                        title={t("login.captchaRefresh")}
                                        onClick={() => {
                                            void refreshCaptcha();
                                            captchaInputRef.current?.focus();
                                        }}
                                    >
                                        {challenge?.image ? (
                                            <img
                                                src={challenge.image}
                                                alt={t("login.captcha")}
                                                className="h-full w-full object-cover"
                                            />
                                        ) : null}
                                        <RotateCw
                                            aria-hidden="true"
                                            className={cn("size-4", loadingCaptcha && "animate-spin")}
                                        />
                                    </button>
                                </InputGroup>
                            </Field>

                            {error ? (
                                <div
                                    key={errorSeq}
                                    role="alert"
                                    className="ocellus-login-error flex items-start gap-2.5 rounded-xl bg-danger-subtle px-3.5 py-2.5 leading-5 text-danger"
                                >
                                    <OctagonAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                                    <span className="min-w-0 wrap-anywhere">{error}</span>
                                </div>
                            ) : null}

                            <Button type="submit" className="mt-1 h-9" busy={busy} disabled={submitDisabled}>
                                {t("login.submit")}
                            </Button>
                        </form>
                    </div>

                    <footer className="flex w-full max-w-[360px] flex-wrap justify-between gap-x-4 gap-y-1 border-t border-border pt-3.5 text-xs text-muted-foreground min-[1600px]:max-w-[400px]">
                        <span>{t("login.console")}</span>
                        <span>{t("login.noAccount")}</span>
                    </footer>
                </main>
            </div>
        </div>
    );
}
