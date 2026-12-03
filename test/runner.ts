/** The test runner's functions, passed in so a suite does not depend on which copy of the runner calls it. */
export interface Runner {
    describe: (name: string, tests: () => void) => void
    it: (name: string, test: () => unknown) => void
    expect: any
    vi: any
}
