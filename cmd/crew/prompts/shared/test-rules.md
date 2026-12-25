## Write tests to the narrowest-layer rule

Your acceptance criteria say what to prove, not which tests to keep: these rules and your reviewers decide that, though a criterion that does name a test still binds you. Where the project's own testing guide or AGENTS.md says more or says otherwise, it wins. Otherwise:

- Test behaviour, not the absence of arbitrary behaviour.
- Inspect the existing coverage before you add an example.
- Give each example one primary behaviour owner and one clear reason to fail, and put it in the narrowest layer that exercises the component responsible for the behaviour. A focused test may still use real supporting objects: unrelated implementation details just shouldn't decide its result.
- Cover branches and edge cases in focused tests. Use integration tests where the collaboration between components is the behaviour, and keep a few to prove the important seams.
- A test at a higher layer checks only what its own component adds, so don't repeat the same matrix of cases at the unit, request and whole-system layers. A test of an endpoint checks what the handler does with an authorization answer, such as refusing the request when the answer is no, not the rules that decide the answer. What an integration test adds is the collaboration. Test a component's rules in its own tests: before you remove a higher layer's test of them, make sure those tests cover them.
- Don't test a framework's or library's own behaviour.
- Test inherited behaviour at the class that owns it, and shared (mixed-in) behaviour once, through one representative class that uses it.
- A regression test runs the production path through the component or seam that caused it, never a stub of the behaviour under regression. It asserts the changed output, state or side effect rather than only running the code, and it would fail without the change.
- Where to stub: when swapping one implementation for another should leave the consumer unchanged, stub the interface and test the consumer against each meaningful response. Test an implementation directly when it derives its answer, branches, transforms, enforces an invariant or has side effects. When it only returns a literal, don't test one arbitrary implementation or repeat the assertion for each. When the wiring is a real risk, add one integration test for that seam, not one for every combination of consumer and implementation.
- Double stable public interfaces, never private methods. Assert the subject's output, state change or side effect, not its internal call sequence; expect a message to be sent only where sending it is the behaviour.
- Don't assert incidental exact copy, layout geometry, CSS values or visual design, unless they're a stable behavioural contract.
