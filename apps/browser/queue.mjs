export class Semaphore {
    constructor(max) {
        this.max = max;
        this.active = 0;
        this.queue = [];
    }

    async acquire() {
        if (this.active < this.max) {
            this.active++;
            return;
        }
        await new Promise((resolve) => this.queue.push(resolve));
    }

    // A released slot passes straight to the next waiter, so a caller arriving before the waiter resumes cannot take it too.
    release() {
        const next = this.queue.shift();
        if (next) next();
        else this.active = Math.max(0, this.active - 1);
    }

    get queued() {
        return this.queue.length;
    }
}

// Serializes tasks per key; a rejected task leaves subsequent ones unblocked.
export class KeyedQueue {
    #tails = new Map();

    run(key, task) {
        const prev = this.#tails.get(key) || Promise.resolve();
        const result = prev.then(() => task());
        const tail = result.then(
            () => {},
            () => {},
        );
        this.#tails.set(key, tail);
        tail.then(() => {
            if (this.#tails.get(key) === tail) this.#tails.delete(key);
        });
        return result;
    }

    get size() {
        return this.#tails.size;
    }
}
