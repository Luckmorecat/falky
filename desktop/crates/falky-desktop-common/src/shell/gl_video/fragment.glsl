#version 150 core
in vec2 uv;
out vec4 color;
uniform sampler2D luma;
uniform sampler2D cb;
uniform sampler2D cr;
void main() {
    vec2 chroma_uv = uv * vec2(textureSize(luma, 0)) / (2.0 * vec2(textureSize(cb, 0)));
    float y = 1.16438356 * (texture(luma, uv).r - 16.0 / 255.0);
    float u = texture(cb, chroma_uv).r - 128.0 / 255.0;
    float v = texture(cr, chroma_uv).r - 128.0 / 255.0;
    color = vec4(y + 1.596027 * v, y - 0.391762 * u - 0.812968 * v, y + 2.017232 * u, 1.0);
}
