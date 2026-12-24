import { FilterSearchSelect, type PillOption, SearchSelect, type SearchOption } from "@ocellus/design";
import { useWorkspaceOptions } from "@/window/lib/workspace-list";

export function WorkspaceFilter({
    label,
    value,
    onChange,
    leading,
    noAll,
    disabled,
}: {
    label: string;
    value: string;
    onChange: (v: string) => void;
    leading?: PillOption<string>[];
    noAll?: boolean;
    disabled?: boolean;
}) {
    const options = useWorkspaceOptions(value);
    return (
        <FilterSearchSelect
            label={label}
            value={value}
            onChange={onChange}
            leading={leading}
            noAll={noAll}
            disabled={disabled}
            {...options}
        />
    );
}

export function WorkspaceSelect({
    id,
    label,
    value,
    onChange,
    leading,
    placeholder,
    disabled,
    className,
}: {
    id?: string;
    label: string;
    value: string;
    onChange: (v: string) => void;
    leading?: SearchOption[];
    placeholder?: string;
    disabled?: boolean;
    className?: string;
}) {
    const options = useWorkspaceOptions(value);
    return (
        <SearchSelect
            id={id}
            label={label}
            value={value}
            onChange={onChange}
            leading={leading}
            placeholder={placeholder}
            disabled={disabled}
            className={className}
            {...options}
        />
    );
}
