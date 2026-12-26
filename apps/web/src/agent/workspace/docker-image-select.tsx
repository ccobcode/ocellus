import { ChevronsUpDown, RotateCw, TriangleAlert } from "lucide-react";
import * as React from "react";
import { OverflowText } from "@ocellus/design";
import { Alert, AlertDescription } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Command, CommandEmpty, CommandInput, CommandItem, CommandList } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { listDockerImages } from "@/agent/lib/client";

export function DockerImageSelect({
    id,
    label,
    socket,
    value,
    inherited,
    onChange,
}: {
    id?: string;
    label: string;
    socket?: string;
    value: string;
    inherited?: string;
    onChange: (image: string) => void;
}) {
    const t = useT();
    const [open, setOpen] = React.useState(false);
    const [search, setSearch] = React.useState("");
    const [attempt, retry] = React.useReducer((n: number) => n + 1, 0);
    const [result, setResult] = React.useState<{
        socket?: string;
        attempt: number;
        outcome: { images: string[] } | { error: string };
    }>();
    const current = result?.attempt === attempt && result.socket === socket ? result.outcome : undefined;
    const images = current && "images" in current ? current.images : undefined;
    const error = current && "error" in current ? current.error : undefined;
    const disabled = !images || (images.length === 0 && inherited === undefined);

    React.useEffect(() => {
        const controller = new AbortController();
        const check = async () => {
            const res = await listDockerImages(socket, controller.signal);
            const outcome: NonNullable<typeof result>["outcome"] = res.ok
                ? { images: res.data }
                : { error: res.message };
            if (!controller.signal.aborted) setResult({ socket, attempt, outcome });
        };
        const timeout = window.setTimeout(check, 350);
        return () => {
            window.clearTimeout(timeout);
            controller.abort();
        };
    }, [socket, attempt]);

    const follow = t("workspace.env.followSettingsPage");
    const changeOpen = (next: boolean) => {
        setOpen(next);
        if (next) setSearch("");
    };
    const pick = (image: string) => {
        onChange(image);
        setOpen(false);
    };
    return (
        <div className="flex min-w-0 max-w-full flex-col gap-2">
            <Popover open={open && !disabled} onOpenChange={changeOpen}>
                <PopoverTrigger asChild>
                    <Button
                        id={id}
                        variant="outline"
                        size="sm"
                        disabled={disabled}
                        aria-label={label}
                        className="w-full justify-between font-normal"
                    >
                        <span className="min-w-0 truncate">
                            {value ? (
                                <span className="font-mono">{value}</span>
                            ) : inherited !== undefined ? (
                                <FollowLabel follow={follow} inherited={inherited} />
                            ) : (
                                t("docker.images.select")
                            )}
                        </span>
                        <ChevronsUpDown className="opacity-50" />
                    </Button>
                </PopoverTrigger>
                <PopoverContent
                    align="start"
                    className="w-(--radix-popover-trigger-width) p-0"
                    onKeyDown={(e) => {
                        if (matchesShortcut(e, "input.confirm")) e.stopPropagation();
                    }}
                >
                    <Command label={label}>
                        <CommandInput
                            placeholder={t("docker.images.search")}
                            value={search}
                            onValueChange={setSearch}
                        />
                        <CommandList>
                            <CommandEmpty />
                            {inherited !== undefined && (
                                <CommandItem
                                    value={follow}
                                    keywords={[inherited]}
                                    checked={!value}
                                    onSelect={() => pick("")}
                                >
                                    <span className="min-w-0 flex-1 truncate">
                                        <FollowLabel follow={follow} inherited={inherited} />
                                    </span>
                                </CommandItem>
                            )}
                            {images?.map((image) => (
                                <CommandItem
                                    className="h-8"
                                    key={image}
                                    value={image}
                                    checked={value === image}
                                    onSelect={() => pick(image)}
                                >
                                    <OverflowText title={image} className="font-mono" />
                                </CommandItem>
                            ))}
                        </CommandList>
                    </Command>
                </PopoverContent>
            </Popover>
            <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                <Button
                    variant="ghost"
                    size="xs"
                    className="-ml-1.5"
                    busy={!current}
                    onClick={() => {
                        setOpen(false);
                        retry();
                    }}
                >
                    {current && <RotateCw />} {t("docker.socket.check")}
                </Button>
                <span role="status">
                    {!current
                        ? t("docker.socket.checking")
                        : images?.length === 0
                          ? t("docker.images.none")
                          : images && t("docker.socket.connected")}
                </span>
            </div>
            {error && (
                <Alert variant="warning">
                    <TriangleAlert />
                    <AlertDescription>{t("docker.socket.failed", { error })}</AlertDescription>
                </Alert>
            )}
        </div>
    );
}

function FollowLabel({ follow, inherited }: { follow: string; inherited: string }) {
    return (
        <>
            {follow}
            {inherited ? <span className="ml-2 font-mono text-muted-foreground">{inherited}</span> : null}
        </>
    );
}
