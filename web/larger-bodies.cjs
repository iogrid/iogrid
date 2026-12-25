// The requests to web that may have a body of more than 64 KB, and how large it may
// be (request-size.cjs). "<method> <path>", each path without a parameter in it.
"use strict";

module.exports = {
  // Its form has a list of addresses without a fixed length: 1 MB is 40,000 of them.
  "POST /api/v1/provide/schedule": 1 << 20,
};
