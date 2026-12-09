---
title: English Earley Parser Demo
author: Example
---

# A Multilingual Parser

The quick brown fox jumps over the lazy dog. Dr. Smith arrived at 5 p.m. She had finished her work.

## Features

- The parser recognizes feature-augmented rules.
- It handles abbreviations such as Dr. Smith and p.m.
- The lexicon supports homographs such as books and runs.
- The parser recognized 42 tokens in 3 sentences.
- The parser ignores comments and code blocks.
- The answer is no.
- John's book is new.
- They don't walk.

| Word | Meaning |
| --- | --- |
| grammar | a set of rules |
| parser | a program |

> A quoted paragraph is parsed.

`inline code is skipped`

[Links](https://example.com) are ignored.

```go
// This code block is skipped.
func main() {}
```

## A Deliberate Error

The cats is sleeping.

## A Question

Can the parser handle abbreviations such as Dr. Smith and p.m.?
