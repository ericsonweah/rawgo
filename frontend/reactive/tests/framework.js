
'use strict';

// src/reactive/tests/framework.js
/**
 * Simple Testing Framework for Reactive
 * -------------------------------------
 * Provides basic testing utilities: describe, it, expect, and summary.
 */
const colors = {
    reset: "\x1b[0m",
    red: "\x1b[31m",
    green: "\x1b[32m",
    yellow: "\x1b[33m",
    blue: "\x1b[34m",
    bold: "\x1b[1m"
};

let passed = 0;
let failed = 0;
const queue = [];

export function describe(suiteName, fn) {
    queue.push(async () => {
        console.log(`\n${colors.blue}${colors.bold}🧪 Suite: ${suiteName}${colors.reset}`);
        // If the suite function is async, await it, otherwise just run
        await fn(); 
    });
}

export function it(testName, fn) {
    queue.push(async () => {
        try {
            await fn();
            console.log(`  ${colors.green}✔ ${testName}${colors.reset}`);
            passed++;
        } catch (e) {
            console.error(`  ${colors.red}✘ ${testName}${colors.reset}`);
            console.error(`    ${colors.yellow}Error: ${e.message}${colors.reset}`);
            failed++;
        }
    });
}

export function expect(actual) {
    return {
        toBe(expected) {
            if (actual !== expected) {
                throw new Error(`Expected '${expected}', but got '${actual}'`);
            }
        },
        toContain(substring) {
            if (!actual.includes(substring)) {
                throw new Error(`Expected string to contain '${substring}', but got '${actual}'`);
            }
        },
        toThrow() {
            if (typeof actual !== 'function') throw new Error('Expect target must be a function for toThrow');
            let threw = false;
            try { actual(); } catch(e) { threw = true; }
            if (!threw) throw new Error('Expected function to throw, but it did not.');
        }
    };
}

export async function summary() {
    // Execute all queued blocks sequentially
    for (const task of queue) {
        await task();
    }

    console.log(`\n${colors.bold}--- Summary ---${colors.reset}`);
    console.log(`${colors.green}Passed: ${passed}${colors.reset}`);
    if (failed > 0) {
        console.log(`${colors.red}Failed: ${failed}${colors.reset}`);
        process.exit(1);
    } else {
        console.log(`${colors.blue}All tests passed! 🚀${colors.reset}`);
        process.exitCode = 0;
    }
}
