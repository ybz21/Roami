import * as THREE from 'three'

export interface AtmospherePalette {
  zenith: number
  horizon: number
  shallowWater: number
  midWater: number
  deepWater: number
  sunColor: number
  sunIntensity: number
  hemiSky: number
  hemiGround: number
  hemiIntensity: number
  fillColor: number
  fillIntensity: number
  fogDensity: number
}

export interface OceanUniforms {
  uTime: { value: number }
  uSunDir: { value: THREE.Vector3 }
  uSunColor: { value: THREE.Color }
  uShallowColor: { value: THREE.Color }
  uMidColor: { value: THREE.Color }
  uDeepColor: { value: THREE.Color }
  uHorizonColor: { value: THREE.Color }
  [uniform: string]: THREE.IUniform<unknown>
}

export interface SkyUniforms {
  uZenithColor: { value: THREE.Color }
  uHorizonColor: { value: THREE.Color }
  uSunDir: { value: THREE.Vector3 }
  uSunColor: { value: THREE.Color }
  [uniform: string]: THREE.IUniform<unknown>
}

export interface AtmosphereRig {
  skyMesh: THREE.Mesh
  skyUniforms: SkyUniforms
  oceanMesh: THREE.Mesh
  oceanUniforms: OceanUniforms
  sunLight: THREE.DirectionalLight
  fillLight: THREE.DirectionalLight
  hemiLight: THREE.HemisphereLight
  ambientLight: THREE.AmbientLight
  geometries: THREE.BufferGeometry[]
  materials: THREE.Material[]
}

const DAY_PALETTE: AtmospherePalette = {
  zenith: 0x5aaae6,
  horizon: 0xe6f4ff,
  shallowWater: 0x5ee6eb,
  midWater: 0x2fb4d9,
  deepWater: 0x1b75a8,
  sunColor: 0xfff3d6,
  sunIntensity: 2.2,
  hemiSky: 0xd6eeff,
  hemiGround: 0x6b8f5e,
  hemiIntensity: 1.0,
  fillColor: 0x9ecaff,
  fillIntensity: 0.45,
  fogDensity: 0.0042,
}

const DAWN_PALETTE: AtmospherePalette = {
  zenith: 0x6b93d6,
  horizon: 0xffdfc8,
  shallowWater: 0x67d8e0,
  midWater: 0x3b9ec4,
  deepWater: 0x235e8f,
  sunColor: 0xffd2a6,
  sunIntensity: 1.75,
  hemiSky: 0xffe8d6,
  hemiGround: 0x5d705c,
  hemiIntensity: 0.9,
  fillColor: 0xc2d8ff,
  fillIntensity: 0.4,
  fogDensity: 0.0048,
}

const SUNSET_PALETTE: AtmospherePalette = {
  zenith: 0x4b5c94,
  horizon: 0xffb894,
  shallowWater: 0x5dbec9,
  midWater: 0x347ca6,
  deepWater: 0x1c456e,
  sunColor: 0xff9d5c,
  sunIntensity: 2.0,
  hemiSky: 0xffccb0,
  hemiGround: 0x4c4254,
  hemiIntensity: 0.85,
  fillColor: 0x99a6ff,
  fillIntensity: 0.42,
  fogDensity: 0.0048,
}

const NIGHT_PALETTE: AtmospherePalette = {
  zenith: 0x0f1a33,
  horizon: 0x223659,
  shallowWater: 0x226685,
  midWater: 0x164463,
  deepWater: 0x0c243d,
  sunColor: 0x9cc4ff,
  sunIntensity: 0.9,
  hemiSky: 0x5378b8,
  hemiGround: 0x1d293b,
  hemiIntensity: 0.58,
  fillColor: 0x4d73b8,
  fillIntensity: 0.3,
  fogDensity: 0.0052,
}

export function createAtmosphereRig(): AtmosphereRig {
  const geometries: THREE.BufferGeometry[] = []
  const materials: THREE.Material[] = []

  const ambientLight = new THREE.AmbientLight(0xffffff, 0.24)
  const hemiLight = new THREE.HemisphereLight(DAY_PALETTE.hemiSky, DAY_PALETTE.hemiGround, DAY_PALETTE.hemiIntensity)

  const sunLight = new THREE.DirectionalLight(DAY_PALETTE.sunColor, DAY_PALETTE.sunIntensity)
  sunLight.position.set(28, 42, 22)
  sunLight.castShadow = true
  sunLight.shadow.mapSize.set(2048, 2048)
  sunLight.shadow.camera.near = 4
  sunLight.shadow.camera.far = 130
  sunLight.shadow.camera.left = -38
  sunLight.shadow.camera.right = 38
  sunLight.shadow.camera.top = 38
  sunLight.shadow.camera.bottom = -38
  sunLight.shadow.bias = -0.0004
  sunLight.shadow.normalBias = 0.03

  const fillLight = new THREE.DirectionalLight(DAY_PALETTE.fillColor, DAY_PALETTE.fillIntensity)
  fillLight.position.set(-28, 20, -24)

  const initialSunDir = new THREE.Vector3(0.55, 0.68, 0.48).normalize()

  // 1. Procedural atmospheric gradient Sky Dome with soft sunlit halo.
  const skyGeo = new THREE.SphereGeometry(420, 32, 20)
  const skyUniforms: SkyUniforms = {
    uZenithColor: { value: new THREE.Color(DAY_PALETTE.zenith) },
    uHorizonColor: { value: new THREE.Color(DAY_PALETTE.horizon) },
    uSunDir: { value: initialSunDir.clone() },
    uSunColor: { value: new THREE.Color(DAY_PALETTE.sunColor) },
  }
  const skyMat = new THREE.ShaderMaterial({
    side: THREE.BackSide,
    depthWrite: false,
    uniforms: skyUniforms,
    vertexShader: `
      varying vec3 vWorldDir;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldDir = normalize(wp.xyz);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: `
      uniform vec3 uZenithColor;
      uniform vec3 uHorizonColor;
      uniform vec3 uSunDir;
      uniform vec3 uSunColor;
      varying vec3 vWorldDir;
      void main() {
        vec3 dir = normalize(vWorldDir);
        float h = clamp(dir.y, 0.0, 1.0);
        vec3 col = mix(uHorizonColor, uZenithColor, pow(h, 0.52));
        float sunAmt = max(dot(dir, normalize(uSunDir)), 0.0);
        col += uSunColor * pow(sunAmt, 14.0) * 0.28;
        col += vec3(1.0, 0.99, 0.94) * smoothstep(0.9965, 0.9992, sunAmt) * 0.85;
        gl_FragColor = vec4(col, 1.0);
      }
    `,
  })
  const skyMesh = new THREE.Mesh(skyGeo, skyMat)
  skyMesh.name = 'procedural-sky-dome'
  geometries.push(skyGeo)
  materials.push(skyMat)

  // 2. Translucent layered Coastal Ocean Shader with multi-directional swells, analytic wave normals,
  // Fresnel sky reflection, sparkling sunlight glints, and drifting wind-foam ribbons.
  const oceanGeo = new THREE.PlaneGeometry(820, 820, 96, 96)
  oceanGeo.rotateX(-Math.PI / 2)
  const oceanUniforms: OceanUniforms = {
    uTime: { value: 0 },
    uSunDir: { value: initialSunDir.clone() },
    uSunColor: { value: new THREE.Color(DAY_PALETTE.sunColor) },
    uShallowColor: { value: new THREE.Color(DAY_PALETTE.shallowWater) },
    uMidColor: { value: new THREE.Color(DAY_PALETTE.midWater) },
    uDeepColor: { value: new THREE.Color(DAY_PALETTE.deepWater) },
    uHorizonColor: { value: new THREE.Color(DAY_PALETTE.horizon) },
  }
  const oceanMat = new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: true,
    uniforms: oceanUniforms,
    vertexShader: `
      uniform float uTime;
      varying vec3 vWorldPos;
      varying vec3 vNormal;
      varying float vCrest;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        float px = wp.x;
        float pz = wp.z;

        // Three gentle cross-swell harmonics moving with the coastal wind.
        float p1 = px * 0.16 + pz * 0.08 + uTime * 1.25;
        float p2 = px * 0.09 - pz * 0.15 + uTime * 0.95;
        float p3 = (px + pz) * 0.24 - uTime * 1.55;

        float h = sin(p1) * 0.11 + cos(p2) * 0.08 + sin(p3) * 0.045;
        float dhdx = cos(p1) * 0.11 * 0.16 - sin(p2) * 0.08 * 0.09 + cos(p3) * 0.045 * 0.24;
        float dhdz = cos(p1) * 0.11 * 0.08 + sin(p2) * 0.08 * 0.15 + cos(p3) * 0.045 * 0.24;

        wp.y += h;
        vNormal = normalize(vec3(-dhdx * 2.4, 1.0, -dhdz * 2.4));
        vCrest = h;
        vWorldPos = wp.xyz;
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: `
      uniform float uTime;
      uniform vec3 uSunDir;
      uniform vec3 uSunColor;
      uniform vec3 uShallowColor;
      uniform vec3 uMidColor;
      uniform vec3 uDeepColor;
      uniform vec3 uHorizonColor;
      varying vec3 vWorldPos;
      varying vec3 vNormal;
      varying float vCrest;

      void main() {
        vec3 N = normalize(vNormal);
        vec3 V = normalize(cameraPosition - vWorldPos);
        vec3 L = normalize(uSunDir);

        float dist = length(vWorldPos.xz);
        float nearMix = smoothstep(14.0, 56.0, dist);
        float farMix = smoothstep(56.0, 170.0, dist);
        vec3 baseCol = mix(uShallowColor, uMidColor, nearMix);
        baseCol = mix(baseCol, uDeepColor, farMix);

        // Soft diffuse wave shading + Fresnel sky bounce.
        float ndl = max(dot(N, L), 0.0);
        float fresnel = pow(1.0 - max(dot(N, V), 0.0), 3.2);
        vec3 col = baseCol * (0.84 + 0.26 * ndl);
        col = mix(col, uHorizonColor, fresnel * 0.34);

        // Crisp stylized sun sparkle dancing across wave facets.
        vec3 H = normalize(L + V);
        float spec = pow(max(dot(N, H), 0.0), 72.0);
        col += uSunColor * spec * 0.72;

        // Wind-blown shimmering surface ripples & airy foam ribbons.
        float r1 = sin(vWorldPos.x * 0.9 + vWorldPos.z * 0.45 + uTime * 1.75);
        float r2 = cos(vWorldPos.x * 0.38 - vWorldPos.z * 0.85 + uTime * 1.35);
        float ripple = smoothstep(0.74, 0.97, r1 * r2);
        float foam = smoothstep(0.14, 0.23, vCrest);
        col = mix(col, vec3(0.95, 0.99, 1.0), ripple * 0.24 + foam * 0.22);

        // Seamless horizon haze blend into sky dome.
        float fog = 1.0 - exp(-pow(dist * 0.0038, 2.0));
        col = mix(col, uHorizonColor, clamp(fog, 0.0, 0.94));

        // Semi-translucent near shore so sculpted sandy seabed & lagoon glow through, opaque offshore.
        float alpha = mix(0.78, 0.96, nearMix);
        gl_FragColor = vec4(col, alpha);
      }
    `,
  })
  const oceanMesh = new THREE.Mesh(oceanGeo, oceanMat)
  oceanMesh.position.set(0, -0.22, 0)
  oceanMesh.renderOrder = 2
  oceanMesh.name = 'animated-coastal-ocean'
  geometries.push(oceanGeo)
  materials.push(oceanMat)

  return {
    skyMesh,
    skyUniforms,
    oceanMesh,
    oceanUniforms,
    sunLight,
    fillLight,
    hemiLight,
    ambientLight,
    geometries,
    materials,
  }
}

function selectPalette(hour: number): AtmospherePalette {
  const h = ((hour % 24) + 24) % 24
  if (h >= 5.5 && h < 7.5) return DAWN_PALETTE
  if (h >= 17.5 && h < 20.0) return SUNSET_PALETTE
  if (h >= 20.0 || h < 5.5) return NIGHT_PALETTE
  return DAY_PALETTE
}

export function applyAtmosphereHour(rig: AtmosphereRig, scene: THREE.Scene, hour: number): void {
  const pal = selectPalette(hour)
  const h = ((hour % 24) + 24) % 24

  // Smooth sun arc across the sky from east (+x) to west (-x).
  const dayT = THREE.MathUtils.clamp((h - 6) / 12, 0, 1)
  const sunAngle = dayT * Math.PI
  const sunDir = new THREE.Vector3(
    Math.cos(sunAngle) * 0.72 + 0.2,
    Math.max(0.24, Math.sin(sunAngle) * 0.85),
    0.45,
  ).normalize()

  scene.background = new THREE.Color(pal.horizon)
  scene.fog = new THREE.FogExp2(pal.horizon, pal.fogDensity)

  rig.skyUniforms.uZenithColor.value.setHex(pal.zenith)
  rig.skyUniforms.uHorizonColor.value.setHex(pal.horizon)
  rig.skyUniforms.uSunColor.value.setHex(pal.sunColor)
  rig.skyUniforms.uSunDir.value.copy(sunDir)

  rig.oceanUniforms.uShallowColor.value.setHex(pal.shallowWater)
  rig.oceanUniforms.uMidColor.value.setHex(pal.midWater)
  rig.oceanUniforms.uDeepColor.value.setHex(pal.deepWater)
  rig.oceanUniforms.uHorizonColor.value.setHex(pal.horizon)
  rig.oceanUniforms.uSunColor.value.setHex(pal.sunColor)
  rig.oceanUniforms.uSunDir.value.copy(sunDir)

  rig.sunLight.color.setHex(pal.sunColor)
  rig.sunLight.intensity = pal.sunIntensity
  rig.hemiLight.color.setHex(pal.hemiSky)
  rig.hemiLight.groundColor.setHex(pal.hemiGround)
  rig.hemiLight.intensity = pal.hemiIntensity
  rig.fillLight.color.setHex(pal.fillColor)
  rig.fillLight.intensity = pal.fillIntensity
}
