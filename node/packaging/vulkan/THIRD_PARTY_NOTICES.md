# Third-party software in the AIs@home engine bundles for AMD cards

The `bin` folder is [llama.cpp](https://github.com/ggml-org/llama.cpp)'s own Vulkan release `b12774`
(commit `171527522610996f5f0acf12334e185156ca8f44`), unmodified: `llama-server` and its libraries. It is
under the MIT License below, which the Apache License in `LICENSE` does **not** cover. Where the Windows
release holds LLVM's OpenMP runtime DLL, that is under Apache-2.0 with LLVM exceptions
(`LICENSE-LLVM-OpenMP` in the same folder). The Vulkan loader and the graphics driver are the machine's
own; none is included.

## llama.cpp

```
MIT License

Copyright (c) 2023-2026 The ggml authors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
