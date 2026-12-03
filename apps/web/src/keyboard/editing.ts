/** 文本控件按词删除, 使用平台分词和原生删除保留 input 事件与撤销历史. */
function previousWordStart(text: string): number {
    const words = [...new Intl.Segmenter(undefined, { granularity: "word" }).segment(text)];
    return words.findLast((word) => word.isWordLike)?.index ?? 0;
}

export function deleteWordBackward(target: Element | null): boolean {
    if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
        if (target.readOnly || target.disabled || target.selectionStart === null || target.selectionEnd === null)
            return false;
        const { selectionStart: start, selectionEnd: end } = target;
        target.setSelectionRange(start === end ? previousWordStart(target.value.slice(0, start)) : start, end);
    } else if (target instanceof HTMLElement && target.isContentEditable) {
        const selection = window.getSelection();
        if (!selection) return false;
        if (selection.isCollapsed) selection.modify("extend", "backward", "word");
    } else return false;
    document.execCommand("delete");
    return true;
}
