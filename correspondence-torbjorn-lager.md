# Correspondence — Torbjörn Lager (Prolog Trinity / Web Prolog)

Thread about **tln** and **tln-prolog**. Personal correspondence — add to
`.gitignore` (or move) if it should not be committed.

Context: Torbjörn Lager, professor emeritus (computational linguistics, U
Gothenburg), author of the ~15-year *Prolog Trinity ecosystem* — Web Prolog,
Prolog agents, the Prolog Web (https://trinity.elfenbenstornet.se/). Forum intro:
https://discourse.prolog-lang.org/t/a-book-of-ideas-and-proposals-for-the-future-of-prolog/189

---

## 1 — Alex → Torbjörn  ·  *sent*

**Subject:** Thoughts on your Trinity proposal — from a tln/Prolog-engine implementer

Hi Torbjörn,

I saw your message on the Prolog forum (https://discourse.prolog-lang.org/t/a-book-of-ideas-and-proposals-for-the-future-of-prolog/189) and found it genuinely interesting — after going through your trinity-demonstrator, I wanted to reach out.

Let me introduce myself: I'm Alex Opak. I build the tln language (http://tln-lang.org/), and as part of it a pure-Go Prolog engine, tln-prolog, with well-founded negation via the alternating fixpoint — so I'm writing from the implementer's chair you invited.

I think we're circling the same question from different sides: what does Prolog become in an AI-saturated world? Your answer is web-native and agent-oriented — give logic programs a place to live and move (actors, mailboxes, rpc/2, backtracking-as-pagination across nodes). tln is a bet on the language itself: a small, readable, deterministic descendant of Prolog that a domain expert — or an LLM — can author, and that stays auditable enough to trust in the loop. An LLM writes the rules once; a deterministic engine then runs them forever, with no model in the runtime.

So the two feel like two halves of one picture. Roughly: Web Prolog distributes and executes; tln governs — auditable, adaptive policy your agents can be held to. My hunch is that the missing piece for agentic Prolog isn't only distribution; it's a governable, LLM-writable policy layer over it. (Like you, I lean on Claude heavily — so this is a bit of provocation meeting provocation.)

No agenda beyond curiosity — I'd genuinely value your perspective on whether that rings true from where you sit.

Best,
Alex Opak
opak.alexandr@gmail.com

---

## 2 — Torbjörn → Alex  ·  *received*

Dear Alex,

Thank you for your kind words. Your letter deserves a proper answer, longer than I have the time to write now. But here are a couple of notes that I made when I browsed the documentation of your system.

I like your approach to negation-through-recursion. `win(X) :- move(X, Y), \+ win(Y)` is precisely where SLDNF falls over and loops, and answering `undefined` — rather than looping is much better. This takes your language closer to the LP ideal.

It made me think about Jos De Roo's EyeProlog (see https://github.com/eyereasoner/eyeprolog) - although he seems to use tabling, and I'm not sure he can handle your win/1 example in a satisfactory way.

However, As I'm aiming for a lingua franca based on ISO Prolog, I guess it's fair to say that my system is closer to his system than it is to your's.

Also, you propose a clean stack — Web Prolog distributes and executes, tln governs. The central claim of my book is that this layering does not hold: language design and distribution mutually constrain one another, and governance falls out of the interaction contract rather than sitting above it. In Trinity, what a node will do for you is determined by which profile it speaks; a public node exposes a deliberately restricted profile, and that restriction *is* the policy. A governing layer above the network presupposes that governance is portable across execution models. I do not think it is.

The most interesting experiment I can imagine between us is not layering at all, but whether tln-prolog could speak the Web Prolog node protocol, so that a Go engine and an SWI-based one federate. That would test both our claims at once, and rather more sharply than agreement would.

With best wishes,
Torbjörn

---

## 3 — Alex → Torbjörn  ·  ⚠️ DRAFT — TO CORRECT, NOT SENT

> This reply still needs work before sending — see the notes below it.

Hi Torbjörn,

Thank you — that's a more generous read than I expected, and your pushback is the good kind: it's right.

On negation: glad the `win/1` behaviour landed. When I checked EyeProlog, you were half-right. It does implement well-founded semantics — but only through a separate `tnot/1` over tabled predicates; ordinary `\+` deliberately stays negation-as-failure. So on `win/1` exactly as you wrote it, with `\+`, EyeProlog won't answer *undefined* — you'd rewrite the body as `tnot(win(Y))`. tln folds the two together: under `:- table`, ordinary `\+` already means the well-founded thing, so the program as written just works — the less ISO-pure choice of the two, and I suspect you'd side with De Roo there: keeping `\+` honest is the safer basis for a lingua franca.

On layering — you've convinced me, and it sharpens the claim rather than sinking it. You're right that governance isn't portable across execution models, and that "what a node will do for you is which profile it speaks."

Which is why your experiment is the right one, and I'd like to take it. If tln-prolog can speak the Web Prolog node protocol, a Go engine and an SWI one federate, and we find out (a) whether the protocol really is an engine-agnostic lingua franca, and (b) whether "governed profile" means anything concrete or evaporates on contact. Failure would teach us more than agreement.

Could you point me at the node protocol — the `/call` and `/portal` contracts, the actor/`rpc` message shapes, whatever's canonical in the demonstrator? tln-prolog is already an ISO-subset Prolog under the tln surface, so speaking Prolog over your protocol is the natural starting point.

With thanks and real interest,
Alex

### Notes for correcting draft #3
- Layering: settled — accept his point cleanly, no push-back, no "governed profile" salvage.
- EyeProlog: checked firsthand (cloned HEAD + profiled). `\+` stays NAF; WFS only
  via `tnot/1`; `win/1` with `\+` does NOT give `undefined`. Separately, its open
  `number_chars` issue (#28) is a failure-driven-loop O(K²), not `number_chars` —
  profile posted to the issue. Draft reflects all this.
- Still open before sending:
  - Whether to commit to the federation experiment now or hedge on scope/timeline.
