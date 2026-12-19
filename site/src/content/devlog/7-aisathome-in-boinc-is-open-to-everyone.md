---
title: "AIs@home in BOINC is open to everyone"
number: 7
date: 2026-12-19
summary: "Open sign-up, Windows, an AMD test version and 236 accepted proofs: what changed in AIs@home since the last post, and what still doesn't work."
publish: true
---

Anyone can now join AIs@home in BOINC, no invitation code needed. I posted about it in the [BOINC forum](https://boinc.berkeley.edu/forum_thread.php?id=15877), and quite a lot of new computers attached. Many of them couldn't get any work though. The most common reason is that the card has less than 16 GB of memory.

At the most, ten volunteer computers had a task at the same time. Thank you to everyone who has tried it!

It went a bit down after that. When a network is this small, one person with four computers makes a big difference. If you tried it and stopped, I would really like to know why.

Since 9 December, volunteers' computers have finished 36 tasks, about 152 hours of work. 13 tasks failed, 8 of them on one computer.

## Windows

The BOINC app now runs on Windows 10 and 11, including on RTX 50 cards. Most of the computers that did work this week run Windows, so this was clearly the thing to fix first.

The engine runs in a restricted process there: low integrity, not allowed to start other programs, and without access to the files where the BOINC client keeps your account keys.

## AMD cards: not there yet

There is now also a test version for AMD cards with 16 GB or more, on Linux and Windows. It uses llama.cpp's Vulkan engine instead of CUDA.

So far one AMD card has finished the speed test, and it was too slow. It might be a problem with the implementation on our end, which I am looking into. The biggest hurdle is that I don't have an AMD card to test on, so I depend on volunteers who turn on "Run test applications" in their project preferences.

## The proofs

[prove2me](https://prove2.me/) has now accepted 236 proofs written by Qwen3.8 27B, up from 105 at the last post. That is out of 381 open lemmas we have tried. Half of the proofs took 0.83 GPU-hours or less. Counting everything that failed too, it is 2.7 GPU-hours per proof since trial 11, when we started to pick the easier lemmas. The [proved theorems page](/science/prove2me/theorems/) has every one of them.

The pace has gone down though. In late November a trial of about 20 lemmas gave 10 to 14 proofs. The last four gave 3 each so far. The model didn't get worse, we are running out of easier lemmas. Of the 331 lemmas I have rated as easy or moderate, we have already proved 220.

So the trials are now mostly made of harder ones, what I call moderate-hard: something like a lemma a master student would need to work on for a while. In the recent trials we proved 8 out of 66 attempts at those. In [dev log 5](/devlog/5-qwen-proofs-on-consumer-hardware/) that number was zero, so it is progress, but it is expensive progress. I have tried four versions of the agent's setup on them, and I can't yet say that one is clearly better than another.

There is no shortage of lemmas though. prove2me has 64,497 open ones right now, but I have only rated a small part of them, and many are too hard for this model.

## Checking the nodes

Last time I listed three things that were under way to make cheating harder. All three are built now, but they are not all switched on:

- **Probes that look like science.** A check can now have the same shape as a real proof request.
- **Consequences that stick.** A pilot that is held also holds the computer behind it, and credit that is withheld counts as an invalid result in BOINC.
- **Re-running real requests.** The gateway can run a small sample of real requests again somewhere else and compare the token probabilities.

The model checks still only observe and report. I don't want to take credit from an honest volunteer because of a limit I set wrong, so withholding credit stays off until the numbers from honest nodes are clean.

Two smaller things: the pilot now checks the SHA-256 of the model file before it starts the engine (last time I wrote that it only checked the size), and if your computer disappears before it reports a task, you still get the credit for the work it did.

## If you don't get any work

I looked at the computers that asked for work and did not get any. These are the two things you can check:

- **The card is too small.** This is the most common one. You need 16 GB of GPU memory, and 8 or 12 GB is not enough for this model.
- **BOINC is not allowed to use enough disk.** A task needs about 17.5 GB, because the model weights are big. You can raise the limit in BOINC's disk settings.

A smaller model for 8 and 12 GB cards would let a lot more people take part, but I haven't found one that is good enough at these proofs yet.

## What I need help with

1. **16 GB and 24 GB NVIDIA cards.** There is work waiting right now.
2. **AMD owners** who are willing to run a test version that will probably fail.
3. **Feedback**, on [GitHub](https://github.com/aisathome/aisathome/issues) or in the [project's forum](https://boinc.aisathome.org/aisathome/forum_index.php). Especially if you tried it and gave up.

## Going forward

A few things I will focus on next:

- **Better verification.** As I described in the previous post, the checks I have today are a bit lacking. I have some plans for a more robust setup that also scales.
- **Gridcoin.** Closing the loop on Gridcoin. I have some ideas on how to support the nodes and network to be integrated with Gridcoin. Don't expect anything big in the start, but a small incentive is the plan.
- **Using AIs@home to develop itself.** This only works on nodes that allow chat and API requests. If you want to help with that, you can switch it on from your [account page](/account).

Everything in the new release is in the [v0.10.0 notes](https://github.com/aisathome/aisathome/releases/tag/v0.10.0).
