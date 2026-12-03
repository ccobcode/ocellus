// 数组的异步遍历: 按先后逐个等回调 (次序和同步的数组方法相同), 不并发. 回调里读写库时用它: 写有先后 (编号, 事件序号), 读跟着写.
// 逐个映射直接用 Array.fromAsync(items, fn); 这里补上它没有的筛选, 遍历与查找.

export async function filterSerial(items, fn) {
    const out = [];
    let index = 0;
    for (const item of items) if (await fn(item, index++, items)) out.push(item);
    return out;
}

export async function forEachSerial(items, fn) {
    let index = 0;
    for (const item of items) await fn(item, index++, items);
}

export async function someSerial(items, fn) {
    let index = 0;
    for (const item of items) if (await fn(item, index++, items)) return true;
    return false;
}

export async function findSerial(items, fn) {
    let index = 0;
    for (const item of items) if (await fn(item, index++, items)) return item;
    return undefined;
}
