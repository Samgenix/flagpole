# Test vectors

[`vectors.json`](vectors.json) holds inputs and the answer every flagpole client must give for them. The Go tests in `client/` and the TypeScript tests in `client-ts/` read the same file, so the two libraries cannot drift apart without a test failing.

- `buckets`: a flag's key (`<tenant>/<key>`), a unit ID, and the bucket (0 to 9,999) the unit falls in.
- `flags`: a flag's value, a unit and its attributes, and whether the flag is on.
- `variants`: an experiment's value, a unit, and the variant the unit gets.

A bucket can be checked without either library. It is the first four bytes of the SHA-256 of `<key>:<unit>`, read as one number, modulo 10,000:

```bash
printf 'demo/new_checkout:ada' | shasum -a 256 | cut -c1-8    # c7310c71
echo $((0xc7310c71 % 10000))    # 433
```

Never change an expected answer to make a test pass: users who already have a flag would lose it. A new case is added with the answer worked out as above.
