#[cfg(test)]
mod scoreboard;

use std::{cell::RefCell, sync::Arc};

use super::software_video::{PlanarFrame, SoftwareFrame, plane_sizes, validated_planes};
use iced::advanced::{Layout, Widget, image, layout, renderer, widget::Tree, widget::tree};
use iced::widget::shader;
use iced::widget::shader::{Pipeline, Primitive, Program, Viewport};
use iced::{Element, Length, Rectangle, Renderer, Size, Theme, mouse};

pub(super) fn widget<'a, Message: 'a>(
    frame: &Arc<dyn PlanarFrame>,
    size: Size,
) -> Element<'a, Message> {
    Element::new(ScreenVideo {
        frame: Arc::clone(frame),
        gpu: shader(Video(Arc::clone(frame)))
            .width(size.width)
            .height(size.height)
            .into(),
    })
}

struct ScreenVideo<'a, Message> {
    frame: Arc<dyn PlanarFrame>,
    gpu: Element<'a, Message>,
}

impl<Message> Widget<Message, Theme, Renderer> for ScreenVideo<'_, Message> {
    fn tag(&self) -> tree::Tag {
        tree::Tag::of::<RefCell<SoftwareFrame>>()
    }

    fn state(&self) -> tree::State {
        tree::State::new(RefCell::new(SoftwareFrame::default()))
    }

    fn children(&self) -> Vec<Tree> {
        vec![Tree::new(self.gpu.as_widget())]
    }

    fn diff(&self, tree: &mut Tree) {
        tree.diff_children(std::slice::from_ref(&self.gpu));
    }

    fn size(&self) -> Size<Length> {
        self.gpu.as_widget().size()
    }

    fn layout(
        &mut self,
        tree: &mut Tree,
        renderer: &Renderer,
        limits: &layout::Limits,
    ) -> layout::Node {
        self.gpu
            .as_widget_mut()
            .layout(&mut tree.children[0], renderer, limits)
    }

    fn draw(
        &self,
        tree: &Tree,
        renderer: &mut Renderer,
        theme: &Theme,
        style: &renderer::Style,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        viewport: &Rectangle,
    ) {
        match renderer {
            Renderer::Primary(_) => self.gpu.as_widget().draw(
                &tree.children[0],
                renderer,
                theme,
                style,
                layout,
                cursor,
                viewport,
            ),
            Renderer::Secondary(software) => {
                let bounds = layout.bounds();
                if let Some(clip) = bounds.intersection(viewport)
                    && let Some(handle) = tree
                        .state
                        .downcast_ref::<RefCell<SoftwareFrame>>()
                        .borrow_mut()
                        .handle(&self.frame)
                {
                    let image =
                        image::Image::new(handle).filter_method(image::FilterMethod::Linear);
                    image::Renderer::draw_image(software, image, bounds, clip);
                }
            }
        }
    }
}

#[derive(Clone, Debug)]
pub(super) struct Video(pub Arc<dyn PlanarFrame>);

impl<Message> Program<Message> for Video {
    type State = ();
    type Primitive = Self;

    fn draw(&self, _: &(), _: mouse::Cursor, _: Rectangle) -> Self {
        self.clone()
    }
}

struct Textures {
    size: (u32, u32),
    planes: [wgpu::Texture; 3],
    bind: wgpu::BindGroup,
    uploaded: Option<Arc<dyn PlanarFrame>>,
}

pub(super) struct VideoPipeline {
    draw: wgpu::RenderPipeline,
    plane_layout: wgpu::BindGroupLayout,
    sampler: wgpu::Sampler,
    textures: Option<Textures>,
    used: bool,
}

impl Primitive for Video {
    type Pipeline = VideoPipeline;

    fn prepare(
        &self,
        pipeline: &mut Self::Pipeline,
        device: &wgpu::Device,
        queue: &wgpu::Queue,
        _: &Rectangle,
        _: &Viewport,
    ) {
        let size = self.0.dimensions();
        let limit = device.limits().max_texture_dimension_2d;
        if size.0 == 0 || size.1 == 0 || size.0 > limit || size.1 > limit {
            return;
        }
        pipeline.used = true;
        if pipeline
            .textures
            .as_ref()
            .is_none_or(|current| current.size != size)
        {
            pipeline.textures = Some(Textures::new(device, pipeline, size));
        }
        let textures = pipeline.textures.as_mut().expect("share textures");
        if textures
            .uploaded
            .as_ref()
            .is_some_and(|previous| Arc::ptr_eq(previous, &self.0))
        {
            return;
        }

        let Some(planes) = validated_planes(self.0.as_ref(), size) else {
            return;
        };
        for ((plane, texture), (width, height)) in planes
            .into_iter()
            .zip(&textures.planes)
            .zip(plane_sizes(size))
        {
            #[cfg(test)]
            crate::perf_fixture::gpu_event(|work| work.uploads += 1);
            queue.write_texture(
                texture.as_image_copy(),
                plane.bytes,
                wgpu::TexelCopyBufferLayout {
                    offset: 0,
                    bytes_per_row: Some(plane.stride as u32),
                    rows_per_image: None,
                },
                extent(width, height),
            );
        }
        textures.uploaded = Some(Arc::clone(&self.0));
    }

    fn draw(&self, pipeline: &Self::Pipeline, pass: &mut wgpu::RenderPass<'_>) -> bool {
        if let Some(textures) = &pipeline.textures
            && textures
                .uploaded
                .as_ref()
                .is_some_and(|uploaded| Arc::ptr_eq(uploaded, &self.0))
        {
            pass.set_pipeline(&pipeline.draw);
            pass.set_bind_group(0, &textures.bind, &[]);
            pass.draw(0..3, 0..1);
        }
        true
    }
}

impl Textures {
    fn new(device: &wgpu::Device, pipeline: &VideoPipeline, size: (u32, u32)) -> Self {
        let planes = plane_sizes(size).map(|(width, height)| {
            device.create_texture(&wgpu::TextureDescriptor {
                label: Some("Falky I420 plane"),
                size: extent(width, height),
                mip_level_count: 1,
                sample_count: 1,
                dimension: wgpu::TextureDimension::D2,
                format: wgpu::TextureFormat::R8Unorm,
                usage: wgpu::TextureUsages::TEXTURE_BINDING | wgpu::TextureUsages::COPY_DST,
                view_formats: &[],
            })
        });
        let [y, u, v] = planes
            .each_ref()
            .map(|plane| plane.create_view(&Default::default()));
        let bind = device.create_bind_group(&wgpu::BindGroupDescriptor {
            label: Some("Falky I420 planes and sampler"),
            layout: &pipeline.plane_layout,
            entries: &[
                texture_binding(0, &y),
                texture_binding(1, &u),
                texture_binding(2, &v),
                wgpu::BindGroupEntry {
                    binding: 3,
                    resource: wgpu::BindingResource::Sampler(&pipeline.sampler),
                },
            ],
        });
        Self {
            size,
            planes,
            bind,
            uploaded: None,
        }
    }
}

impl Pipeline for VideoPipeline {
    fn new(device: &wgpu::Device, _: &wgpu::Queue, format: wgpu::TextureFormat) -> Self {
        let shader = device.create_shader_module(wgpu::ShaderModuleDescriptor {
            label: Some("Falky screen share"),
            source: wgpu::ShaderSource::Wgsl(include_str!("share_video.wgsl").into()),
        });
        let plane_layout = device.create_bind_group_layout(&wgpu::BindGroupLayoutDescriptor {
            label: Some("Falky screen share layout"),
            entries: &[
                texture_layout(0),
                texture_layout(1),
                texture_layout(2),
                wgpu::BindGroupLayoutEntry {
                    binding: 3,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Sampler(wgpu::SamplerBindingType::Filtering),
                    count: None,
                },
            ],
        });
        let layout = device.create_pipeline_layout(&wgpu::PipelineLayoutDescriptor {
            label: Some("Falky screen share pipeline layout"),
            bind_group_layouts: &[&plane_layout],
            push_constant_ranges: &[],
        });
        let constants = [("SRGB_TARGET", f64::from(format.is_srgb()))];
        let draw = device.create_render_pipeline(&wgpu::RenderPipelineDescriptor {
            label: Some("Falky screen share pipeline"),
            layout: Some(&layout),
            vertex: wgpu::VertexState {
                module: &shader,
                entry_point: Some("vertex"),
                compilation_options: Default::default(),
                buffers: &[],
            },
            fragment: Some(wgpu::FragmentState {
                module: &shader,
                entry_point: Some("fragment"),
                compilation_options: wgpu::PipelineCompilationOptions {
                    constants: &constants,
                    ..Default::default()
                },
                targets: &[Some(wgpu::ColorTargetState {
                    format,
                    blend: None,
                    write_mask: wgpu::ColorWrites::ALL,
                })],
            }),
            primitive: wgpu::PrimitiveState::default(),
            depth_stencil: None,
            multisample: wgpu::MultisampleState::default(),
            multiview: None,
            cache: None,
        });
        let sampler = device.create_sampler(&wgpu::SamplerDescriptor {
            label: Some("Falky screen share sampler"),
            mag_filter: wgpu::FilterMode::Linear,
            min_filter: wgpu::FilterMode::Linear,
            ..Default::default()
        });
        Self {
            draw,
            plane_layout,
            sampler,
            textures: None,
            used: false,
        }
    }

    fn trim(&mut self) {
        if !std::mem::take(&mut self.used) {
            self.textures = None;
        }
    }
}

fn texture_layout(binding: u32) -> wgpu::BindGroupLayoutEntry {
    wgpu::BindGroupLayoutEntry {
        binding,
        visibility: wgpu::ShaderStages::FRAGMENT,
        ty: wgpu::BindingType::Texture {
            sample_type: wgpu::TextureSampleType::Float { filterable: true },
            view_dimension: wgpu::TextureViewDimension::D2,
            multisampled: false,
        },
        count: None,
    }
}

fn texture_binding(binding: u32, view: &wgpu::TextureView) -> wgpu::BindGroupEntry<'_> {
    wgpu::BindGroupEntry {
        binding,
        resource: wgpu::BindingResource::TextureView(view),
    }
}

fn extent(width: u32, height: u32) -> wgpu::Extent3d {
    wgpu::Extent3d {
        width,
        height,
        depth_or_array_layers: 1,
    }
}
